# RDKrawler

**Web Intelligence Engine — crawl anything, discover everything.**

[![CI](https://github.com/rsdenck/rdkrawler/actions/workflows/ci.yml/badge.svg)](https://github.com/rsdenck/rdkrawler/actions/workflows/ci.yml)

RDKrawler é um motor modular de crawling e agregação de busca. Este repositório
contém os **Milestones 1–3**: binário CLI em Go com crawler HTTP concorrente,
extração de conteúdo, armazenamento JSONL, um sidecar Python opcional de
extração, busca web agregada via provedores plugáveis (DuckDuckGo incluído) e um
índice full-text local em SQLite FTS5.

## O que já funciona

| Componente | Estado |
|---|---|
| CLI (`rdkrawler`) | `version`, `config`, `search`, `crawl`, `index`, `find`, `export`, `sidecar` |
| Busca web | interface `search.Provider`, DuckDuckGo (HTML + lite, sem API key), merge e dedupe entre provedores |
| Índice | SQLite FTS5 puro Go (sem CGO), ranking BM25, snippets com destaque, upsert por URL |
| Crawler | BFS por níveis, profundidade, limite de páginas, escopo de domínio, workers concorrentes, shutdown gracioso |
| HTTP | timeout, limite de redirects, `robots.txt`, rate limit por host, retry com backoff + jitter, `Retry-After`, limite de corpo |
| Segurança | bloqueio de loopback/IPs privados (SSRF), sem credenciais hardcoded, `robots.txt` por padrão |
| Extração | título, meta description/OpenGraph, canonical, `lang`, texto visível, links resolvidos, fingerprint SHA-256 |
| Normalização | lowercase de scheme/host, portas default, fragmentos, parâmetros de tracking, dot-segments, dedupe |
| Storage | JSONL append-only com dedupe por URL/query e leitura tolerante a linhas corrompidas |
| Sidecar Python | HTTP stdlib, `/health` e `/extract`, fallback automático para Go |
| Qualidade | testes com `-race`, `go vet`, `golangci-lint`, CI multiplataforma, `govulncheck` |

Ainda **não** incluído (próximos milestones): API REST e sistema de plugins.

## Requisitos

- Go **1.26+** (o `go.mod` fixa a versão mínima)
- Python **3.9+** (apenas para o sidecar opcional)
- `make` (opcional)

O driver SQLite (`modernc.org/sqlite`) é puro Go, então builds e
cross-compiles não exigem CGO.

## Build

```bash
make build            # gera dist/rdkrawler
# ou
go build -o dist/rdkrawler ./cmd/rdkrawler
```

## Quickstart

```bash
# 1. Configuração (opcional: funciona sem arquivo, com defaults)
./dist/rdkrawler config init
./dist/rdkrawler config show

# 2. Busca web (DuckDuckGo por padrão), com merge e dedupe
./dist/rdkrawler search "golang web crawler" --limit 10

# 3. Buscar e já crawlear todos os resultados (depth 0 = só as páginas)
./dist/rdkrawler search "golang web crawler" --crawl --crawl-depth 0

# 4. Crawl de um site, 2 níveis, no máximo 30 páginas
./dist/rdkrawler crawl https://example.com --depth 2 --max-pages 30

# 5. Ver o resultado como tabela
./dist/rdkrawler crawl https://example.com --depth 1 --format table

# 6. Busca full-text local no índice (BM25 + snippets)
./dist/rdkrawler find "golang crawler" --limit 5

# 7. (Re)construir o índice a partir do crawl.jsonl
./dist/rdkrawler index --rebuild

# 8. Exportar o armazenamento para CSV
./dist/rdkrawler export --format csv --output results.csv
./dist/rdkrawler export --type search --format csv --output search.csv

# 9. Sidecar Python (opcional)
./dist/rdkrawler sidecar start
./dist/rdkrawler sidecar status
```

Por padrão os resultados são impressos em **stdout** e também gravados em
`./data/crawl.jsonl` (crawl) ou `./data/search.jsonl` (busca). O crawl também
atualiza o índice `./data/index.db`. Use `--no-store` para não persistir os
registros brutos, `--no-index` para não atualizar o índice ou `-o arquivo` para
salvar a saída em um arquivo.

## Comandos

```text
rdkrawler version
rdkrawler config init|show|path
rdkrawler search <termos> [flags]
rdkrawler crawl <url> [url...] [flags]
rdkrawler index [--source arquivo] [--rebuild]
rdkrawler find <termos> [flags]
rdkrawler export [--type crawl|search] [--input arquivo] [--format csv|json|jsonl|table] [--output arquivo]
rdkrawler sidecar start|status
```

Flags úteis de `find`:

| Flag | Descrição |
|---|---|
| `-n, --limit N` | máximo de hits (default `10`) |
| `--offset N` | pula os primeiros N hits |
| `--format table\|jsonl\|json\|csv` | formato de saída |
| `-o, --output arquivo` | grava a saída em arquivo |

Flags úteis de `search`:

| Flag | Descrição |
|---|---|
| `-p, --provider NOME` | provedor ou lista separada por vírgula (default: `search.providers`); `all` usa todos |
| `-n, --limit N` | máximo de resultados após merge/dedupe (default `10`) |
| `--region br-pt` | dica de região do provedor |
| `--safe-search` | safe search (`true` por padrão; use `--safe-search=false` para desligar) |
| `--timeout 15s` | timeout por requisição |
| `--format table\|jsonl\|json` | formato de saída |
| `-o, --output arquivo` | grava a saída em arquivo |
| `--no-store` | não grava em `search.jsonl` |
| `--crawl` | crawla cada URL retornada após a busca |
| `--crawl-depth N` | profundidade do crawl disparado por `--crawl` |
| `--crawl-max-pages N` | orçamento de páginas do crawl disparado por `--crawl` |
| `--no-index` | não atualiza o índice full-text durante `--crawl` |

Flags úteis de `crawl`:

| Flag | Descrição |
|---|---|
| `--depth N` | profundidade máxima (`0` = apenas a seed; default `1`) |
| `--max-pages N` | orçamento total de páginas |
| `--concurrency N` | workers simultâneos |
| `--timeout 15s` | timeout por requisição |
| `--include-subdomains` | permite o domínio registrável inteiro, não só o host da seed |
| `--no-robots` | ignora `robots.txt` (não recomendado) |
| `--no-store` | não grava no armazenamento JSONL |
| `--no-index` | não atualiza o índice full-text |
| `--format jsonl\|json\|table` | formato de saída |
| `-o, --output arquivo` | grava a saída em arquivo |

Flags globais: `--config`, `--log-level`, `--log-format`, `--version`.

## Configuração

Precedência: **flags > variáveis `RDK_*` > arquivo > defaults**.

```yaml
crawl:
  max_depth: 1
  max_pages: 50
  concurrency: 4
  timeout: 15s
  user_agent: rdkrawler/0.1 (+https://github.com/rsdenck/rdkrawler)
  obey_robots: true
  rate_limit_rps: 2
  burst: 1
  retries: 2
  retry_backoff: 500ms
  max_body_bytes: 5242880
  allow_private_ips: false
  include_subdomains: false
search:
  providers: [duckduckgo]
  max_results: 10
  timeout: 15s
  region: ""
  safe_search: true
  retries: 2
  rate_limit_rps: 1
  user_agent: ""          # vazio usa crawl.user_agent
storage:
  type: jsonl
  path: ./data
index:
  enabled: true
  path: ""                # vazio usa <storage.path>/index.db
logging:
  level: info
  format: text
sidecar:
  enabled: false
  url: http://127.0.0.1:8765
```

Variáveis de ambiente seguem o padrão `RDK_<SEÇÃO>_<CAMPO>`, por exemplo
`RDK_CRAWL_MAX_PAGES=100`, `RDK_CRAWL_OBEY_ROBOTS=false`,
`RDK_STORAGE_PATH=/tmp/crawl`, `RDK_LOGGING_FORMAT=json`,
`RDK_SIDECAR_ENABLED=true`, `RDK_SEARCH_PROVIDERS=duckduckgo`,
`RDK_SEARCH_MAX_RESULTS=20`, `RDK_SEARCH_SAFE_SEARCH=false`,
`RDK_INDEX_ENABLED=false`, `RDK_INDEX_PATH=/tmp/index.db`.

O arquivo é resolvido nesta ordem: `--config`, `./rdkrawler.yaml`,
`./rdkrawler.yml`, `$XDG_CONFIG_HOME/rdkrawler/config.yaml`.

## Arquitetura

```text
cmd/rdkrawler/          entrypoint
internal/
  cli/                  comandos cobra, saída JSON/JSONL/CSV/tabela
  config/               defaults, arquivo, env, validação, Duration YAML
  logging/              slog (text/json)
  urlx/                 normalização, escopo, resolução, hash
  fetcher/              HTTP, robots.txt, rate limit, retry, SSRF guard
  crawl/                frontier BFS, workers, profundidade, limites
  search/               interface Provider, Result, Dedupe
  search/duckduckgo/    provedor DuckDuckGo (HTML + lite)
  extract/              HTML -> título, meta, texto, links, fingerprint
  index/                índice full-text SQLite FTS5, BM25, snippets
  model/                Record e Query compartilhados
  storage/              interface + backend JSONL (crawl e search)
  sidecar/              cliente HTTP do sidecar Python
sidecar/                serviço Python stdlib (/health, /extract)
```

Fluxo de indexação: cada `model.Record` válido do crawl é convertido em
`index.Document` e sofre upsert por URL no FTS5 (`--no-index` desativa). O
comando `index` reconstrói o índice a partir de `crawl.jsonl`, e `find` consulta
com BM25 (peso maior para título, depois descrição e conteúdo), com todos os
termos em AND e snippets destacados. Em corpora muito pequenos o IDF do BM25
pode zerar os scores; a ordenação por relevância continua válida.

Fluxo de busca: `search` consulta cada provedor configurado → `search.Dedupe`
remove URLs repetidas preservando o melhor rank → resultados vão para
`search.jsonl` → a CLI imprime. Com `--crawl`, as URLs viram seeds do crawler e
passam pelo mesmo pipeline HTTP/extração/storage/indexação do comando `crawl`.

Fluxo de crawl: `crawl` normaliza as seeds → agenda por nível → `fetcher` aplica
políticas HTTP → `extract` produz conteúdo → `crawl` monta `model.Record` →
storage persiste e a CLI imprime. Links fora do escopo, duplicados ou além de
`max_depth`/`max_pages` são descartados antes do fetch.

## Desenvolvimento

```bash
make test          # go test ./...
make test-race     # go test -race ./...
make cover         # cobertura
make vet           # go vet ./...
make lint          # golangci-lint (requer instalação local)
make sidecar-test  # testes do Python
make check         # fmt + vet + test + sidecar-test
```

## CI

`.github/workflows/ci.yml` roda em push para `main`, pull requests e execução
manual:

- **Lint**: `gofmt -l`, `go vet`, `golangci-lint` (config v2).
- **Test**: matriz Ubuntu/macOS (com `-race`) e Windows, com upload de cobertura.
- **Build**: cross-compile Linux/macOS/Windows em amd64 e arm64, com checksums.
- **Python**: matriz 3.9/3.12, `compileall`, testes unitários e smoke test HTTP
  real do sidecar.
- **Vulnerability check**: `govulncheck ./...`.
- **CI result**: job agregador que falha se qualquer etapa obrigatória falhar.

Há também `.github/workflows/release.yml`: publicar uma tag `v*` compila todos
os binários, empacota o sidecar, gera checksums e cria a release no GitHub.

## Ética e conformidade

O crawler respeita `robots.txt` por padrão, aplica rate limit por host e envia
User-Agent identificável. Use `--no-robots` e `allow_private_ips: true` apenas
em ambientes controlados. O provedor DuckDuckGo usa os endpoints HTML públicos,
aplica rate limit, detecta bloqueios/bloqueio anti-bot e não requer API key;
respeite os termos de uso e prefira uma API oficial quando disponível. Respeite
os termos de uso dos sites e a legislação aplicável.

## Roadmap (próximos milestones)

1. API REST para busca, jobs e retrieval.
2. Sistema de plugins (providers, extratores, storage).
3. Enriquecimento Python mais rico (documentos, NLP).
4. Busca híbrida: juntar resultados web e locais em um único ranking.
