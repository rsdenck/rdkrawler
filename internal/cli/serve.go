package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/rsdenck/rdkrawler/internal/api"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/storage"
)

type serveFlags struct {
	addr  string
	token string
}

func (a *app) newServeCmd() *cobra.Command {
	flags := &serveFlags{}

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API server",
		Long: "Start the REST API exposing web search, local full-text search,\n" +
			"stored result retrieval and asynchronous crawl jobs. Binds to\n" +
			"api.addr and optionally requires a bearer token via api.token.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runServe(cmd, flags)
		},
	}

	cmd.Flags().StringVar(&flags.addr, "addr", "", "listen address, e.g. 127.0.0.1:8080 (overrides api.addr)")
	cmd.Flags().StringVar(&flags.token, "token", "", "bearer token (overrides api.token; prefer RDK_API_TOKEN)")

	return cmd
}

func (a *app) runServe(cmd *cobra.Command, flags *serveFlags) error {
	cfg, err := a.load()
	if err != nil {
		return err
	}
	logger, err := a.log()
	if err != nil {
		return err
	}

	effective := *cfg
	if flags.addr != "" {
		effective.API.Addr = flags.addr
	}
	if flags.token != "" {
		effective.API.Token = flags.token
	}

	store, err := storage.New(effective.Storage.Type, effective.Storage.Path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := store.Close(); closeErr != nil {
			logger.Warn("close store", "error", closeErr)
		}
	}()

	searchStore, err := storage.NewSearch(effective.Storage.Type, effective.Storage.Path)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := searchStore.Close(); closeErr != nil {
			logger.Warn("close search store", "error", closeErr)
		}
	}()

	var idx index.Index
	if effective.Index.Enabled {
		idx, err = index.Open(index.ResolvePath(effective.Index.Path, effective.Storage.Path))
		if err != nil {
			return err
		}
		defer closeIndexReadOnly(idx, logger)
	}

	server, err := api.New(cmd.Context(), api.Deps{
		Config:          &effective,
		Logger:          logger,
		Store:           store,
		SearchStore:     searchStore,
		Index:           idx,
		ProviderFactory: api.ProviderFactory(a.providerFactoryWithPlugins(cmd.Context(), defaultProvider)),
		Enricher:        a.composeEnricher(cmd.Context(), &effective, logger),
		Version:         Version,
	})
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if closeErr := server.Close(ctx); closeErr != nil {
			logger.Warn("close api server", "error", closeErr)
		}
	}()

	httpServer := &http.Server{
		Addr:              effective.API.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       effective.API.ReadTimeout.Duration,
		WriteTimeout:      effective.API.WriteTimeout.Duration,
		IdleTimeout:       effective.API.IdleTimeout.Duration,
		MaxHeaderBytes:    1 << 20,
		BaseContext: func(net.Listener) context.Context {
			return cmd.Context()
		},
	}

	listener, err := net.Listen("tcp", effective.API.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", effective.API.Addr, err)
	}
	defer func() { _ = listener.Close() }()

	authEnabled := effective.API.Token != ""
	logger.Info("api server listening",
		"addr", listener.Addr().String(),
		"auth", authEnabled,
		"index", idx != nil,
	)
	if !authEnabled && !isLoopbackAddr(listener.Addr()) {
		logger.Warn("api is listening on a non-loopback address without authentication; set api.token or RDK_API_TOKEN")
	}

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.Serve(listener)
	}()

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("api server: %w", err)
		}
		return nil
	case <-cmd.Context().Done():
		logger.Info("api server shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown api server: %w", err)
		}
		if err := <-serveErr; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("api server: %w", err)
		}
		return nil
	}
}

func isLoopbackAddr(addr net.Addr) bool {
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok {
		host, _, err := net.SplitHostPort(addr.String())
		if err != nil {
			return false
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return tcpAddr.IP.IsLoopback()
}
