package urlx

import "testing"

func TestNormalize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "lowercases scheme and host", input: "HTTPS://Example.COM/Path", want: "https://example.com/Path"},
		{name: "drops default https port", input: "https://example.com:443/x", want: "https://example.com/x"},
		{name: "drops default http port", input: "http://example.com:80/x", want: "http://example.com/x"},
		{name: "keeps non default port", input: "http://example.com:8080/x", want: "http://example.com:8080/x"},
		{name: "empty path becomes root", input: "https://example.com", want: "https://example.com/"},
		{name: "drops fragment", input: "https://example.com/a#section", want: "https://example.com/a"},
		{name: "drops tracking params and sorts query", input: "https://example.com/?utm_source=x&b=2&a=1&fbclid=z", want: "https://example.com/?a=1&b=2"},
		{name: "resolves dot segments and duplicate slashes", input: "http://example.com/a//b/./c/../d", want: "http://example.com/a/b/d"},
		{name: "keeps trailing slash", input: "https://example.com/a/", want: "https://example.com/a/"},
		{name: "drops credentials", input: "https://user:pass@example.com/x", want: "https://example.com/x"},
		{name: "adds https to scheme-less input", input: "example.com/x", want: "https://example.com/x"},
		{name: "keeps ipv6 host and port", input: "http://[::1]:8080/x", want: "http://[::1]:8080/x"},
		{name: "rejects unsupported scheme", input: "ftp://example.com/x", wantErr: true},
		{name: "rejects empty input", input: "   ", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := Normalize(test.input)
			if test.wantErr {
				if err == nil {
					t.Fatalf("Normalize(%q) = %q, want error", test.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Normalize(%q) error: %v", test.input, err)
			}
			if got != test.want {
				t.Fatalf("Normalize(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestKey(t *testing.T) {
	t.Parallel()

	a := Key("https://example.com/a")
	b := Key("https://example.com/a")
	c := Key("https://example.com/b")
	if a != b {
		t.Fatal("expected identical keys for identical urls")
	}
	if a == c {
		t.Fatal("expected different keys for different urls")
	}
	if len(a) != 64 {
		t.Fatalf("expected 64 hex characters, got %d", len(a))
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()

	tests := []struct {
		base, ref, want string
		wantErr         bool
	}{
		{base: "https://example.com/a/b", ref: "../c", want: "https://example.com/c"},
		{base: "https://example.com/a/b", ref: "/root", want: "https://example.com/root"},
		{base: "https://example.com/a/", ref: "child?utm_source=x", want: "https://example.com/a/child"},
		{base: "https://example.com/a", ref: "mailto:x@example.com", wantErr: true},
		{base: "https://example.com/a", ref: "javascript:void(0)", wantErr: true},
		{base: "https://example.com/a", ref: "", wantErr: true},
	}

	for _, test := range tests {
		got, err := Resolve(test.base, test.ref)
		if test.wantErr {
			if err == nil {
				t.Fatalf("Resolve(%q, %q) = %q, want error", test.base, test.ref, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Resolve(%q, %q) error: %v", test.base, test.ref, err)
		}
		if got != test.want {
			t.Fatalf("Resolve(%q, %q) = %q, want %q", test.base, test.ref, got, test.want)
		}
	}
}

func TestInScope(t *testing.T) {
	t.Parallel()

	tests := []struct {
		candidate, root string
		subdomains      bool
		want            bool
	}{
		{candidate: "https://example.com/a", root: "example.com", want: true},
		{candidate: "https://www.example.com/a", root: "example.com", want: false},
		{candidate: "https://www.example.com/a", root: "example.com", subdomains: true, want: true},
		{candidate: "https://example.com/a", root: "https://example.com/start", want: true},
		{candidate: "https://evil.com/a", root: "example.com", subdomains: true, want: false},
		{candidate: "https://blog.example.co.uk/a", root: "example.co.uk", subdomains: true, want: true},
		{candidate: "https://example.co.uk/a", root: "blog.example.co.uk", subdomains: false, want: false},
	}

	for _, test := range tests {
		if got := InScope(test.candidate, test.root, test.subdomains); got != test.want {
			t.Errorf("InScope(%q, %q, %v) = %v, want %v", test.candidate, test.root, test.subdomains, got, test.want)
		}
	}
}

func TestRegistrableDomain(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"blog.example.co.uk": "example.co.uk",
		"example.com":        "example.com",
		"localhost":          "localhost",
		"127.0.0.1":          "127.0.0.1",
	}
	for host, want := range tests {
		if got := RegistrableDomain(host); got != want {
			t.Errorf("RegistrableDomain(%q) = %q, want %q", host, got, want)
		}
	}
}
