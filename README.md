# RDKrawler

**Web Intelligence Engine: crawl anything, discover everything.**

[![CI](https://github.com/rsdenck/rdkrawler/actions/workflows/ci.yml/badge.svg)](https://github.com/rsdenck/rdkrawler/actions/workflows/ci.yml)

RDKrawler é um motor modular de crawling e agregação de busca. Este repositório
contém os **Milestones 1 a 5**: binário CLI em Go com crawler HTTP concorrente,
extração de conteúdo, armazenamento JSONL, um sidecar Python opcional de
extração, busca web agregada via provedores plugáveis (DuckDuckGo incluído), um
índice full-text local em SQLite FTS5, uma API REST com jobs assíncronos de
crawl, um sistema de plugins fora de processo (providers e extratores) e busca
híbrida que combina o índice local com a busca web.

## O que já funciona

| Componente | Estado |
|---|---|
| CLI (`rdkrawler`) | `version`, `config`, `search`, `crawl`, `index`, `find`, `export`, `sidecar`, `serve`, `plugin` |
| API REST | busca web, busca local, retrieval de páginas/resultados, providers, jobs assíncronos com cancelamento |
| Plugins | providers e extratores fora de processo via JSON-RPC stdio (qualquer linguagem), configurados por YAML |
| Busca híbrida | `search --hybrid` e `/api/v1/search?hybrid=1` combinam hits do índice local (boost) com a busca web |
| Busca web | interface `search.Provider`, DuckDuckGo (HTML + lite, sem API key), merge e dedupe entre provedores |
| Índice | SQLite FTS5 puro Go (sem CGO), ranking BM25, snippets com destaque, upsert por URL |
| Crawler | BFS por níveis, profundidade, limite de páginas, escopo de domínio, workers concorrentes, shutdown gracioso |
| HTTP | timeout, limite de redirects, `robots.txt`, rate limit por host, retry com backoff + jitter, `Retry-After`, limite de corpo |
| Segurança | bloqueio de loopback/IPs privados (SSRF), sem credenciais hardcoded, `robots.txt` por padrão, API em loopback com auth opcional |
| Extração | título, meta description/OpenGraph, canonical, `lang`, texto visível, links resolvidos, fingerprint SHA-256 |
| Normalização | lowercase de scheme/host, portas default, fragmentos, parâmetros de tracking, dot-segments, dedupe |
| Storage | JSONL append-only com dedupe por URL/query e leitura tolerante a linhas corrompidas |
| Sidecar Python | HTTP stdlib, `/health` e `/extract` (título, texto, metadata, links), fallback automático para Go |
| Qualidade | testes com `-race`, `go vet`, `golangci-lint`, CI multiplataforma, `govulncheck` |

Ainda **não** incluído (próximos milestones): provedores built-in adicionais
(Bing/Google Programmable Search), backends de storage além de JSONL e
enriquecimento ML/NLP no sidecar.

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

# 9. API REST (loopback por padrão; use RDK_API_TOKEN para autenticação)
./dist/rdkrawler serve --addr 127.0.0.1:8080
curl 'http://127.0.0.1:8080/api/v1/search?q=golang+crawler&limit=5'

# 10. Sidecar Python (opcional)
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
rdkrawler serve [--addr host:porta] [--token segredo]
rdkrawler export [--type crawl|search] [--input arquivo] [--format csv|json|jsonl|table] [--output arquivo]
rdkrawler sidecar start|status
rdkrawler plugin list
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
| `--hybrid` | combina hits do índice local (boost) com os resultados web |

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

Flags úteis de `serve`:

| Flag | Descrição |
|---|---|
| `--addr host:porta` | endereço de escuta (default `api.addr`, `127.0.0.1:8080`) |
| `--token segredo` | exige `Authorization: Bearer` (prefira `RDK_API_TOKEN` para não expor o segredo no histórico do shell) |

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
api:
  addr: 127.0.0.1:8080    # loopback por padrão
  token: ""               # vazio desativa auth; prefira RDK_API_TOKEN
  read_timeout: 10s
  write_timeout: 30s
  idle_timeout: 60s
  max_jobs: 100
  max_concurrent_jobs: 2
logging:
  level: info
  format: text
sidecar:
  enabled: false
  url: http://127.0.0.1:8765
plugins: []               # providers/extratores fora de processo (ver seção Plugins)
```

Variáveis de ambiente seguem o padrão `RDK_<SEÇÃO>_<CAMPO>`, por exemplo
`RDK_CRAWL_MAX_PAGES=100`, `RDK_CRAWL_OBEY_ROBOTS=false`,
`RDK_STORAGE_PATH=/tmp/crawl`, `RDK_LOGGING_FORMAT=json`,
`RDK_SIDECAR_ENABLED=true`, `RDK_SEARCH_PROVIDERS=duckduckgo`,
`RDK_SEARCH_MAX_RESULTS=20`, `RDK_SEARCH_SAFE_SEARCH=false`,
`RDK_INDEX_ENABLED=false`, `RDK_INDEX_PATH=/tmp/index.db`,
`RDK_API_ADDR=127.0.0.1:9090`, `RDK_API_TOKEN=...`,
`RDK_API_MAX_JOBS=50`, `RDK_API_MAX_CONCURRENT_JOBS=4`.

O `config show` mascara `api.token` como `***`, mas ainda é recomendado manter o
segredo fora do arquivo de configuração e fornecê-lo via `RDK_API_TOKEN`.

O arquivo é resolvido nesta ordem: `--config`, `./rdkrawler.yaml`,
`./rdkrawler.yml`, `$XDG_CONFIG_HOME/rdkrawler/config.yaml`.

## Arquitetura

```text
cmd/rdkrawler/          entrypoint
internal/
  cli/                  comandos cobra, saída JSON/JSONL/CSV/tabela
  api/                  servidor REST, auth, retrieval e jobs de crawl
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
  plugin/               manager JSON-RPC stdio + adapters provider/extractor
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

Fluxo da API: `serve` abre o storage, o search storage e (se habilitado) o
índice; requisições de busca usam os mesmos provedores e o mesmo índice da CLI.
Jobs de crawl rodam em background com limite de concorrência, reaproveitam o
pipeline do crawler, persistem em `crawl.jsonl`, atualizam o FTS5 e expõem
status/progresso/cancelamento via REST.

## API REST

`rdkrawler serve` inicia a API em `127.0.0.1:8080` por padrão. Ela expõe busca
web, busca local, retrieval dos resultados persistidos e jobs assíncronos de
crawl. A autenticação é opcional: quando `api.token`/`RDK_API_TOKEN` está
definido, todos os endpoints `/api/v1/*` exigem
`Authorization: Bearer <token>`; `/healthz` permanece público para liveness.

```bash
# terminal 1
./dist/rdkrawler serve

# terminal 2: busca web (não persiste; use a CLI ou um job para persistir)
curl 'http://127.0.0.1:8080/api/v1/search?q=golang+crawler&limit=5'

# busca full-text local
curl 'http://127.0.0.1:8080/api/v1/find?q=golang&limit=5'

# cria um job de crawl assíncrono
curl -X POST 'http://127.0.0.1:8080/api/v1/jobs' \
  -H 'Content-Type: application/json' \
  -d '{"urls":["https://example.com"],"depth":1,"max_pages":20}'

# acompanha e cancela
curl 'http://127.0.0.1:8080/api/v1/jobs/<id>'
curl -X DELETE 'http://127.0.0.1:8080/api/v1/jobs/<id>'
```

Com token:

```bash
RDK_API_TOKEN=segredo ./dist/rdkrawler serve
curl -H 'Authorization: Bearer segredo' \
  'http://127.0.0.1:8080/api/v1/pages?limit=10'
```

### Endpoints

| Método | Caminho | Descrição |
|---|---|---|
| `GET` | `/healthz` | liveness público com versão |
| `GET` | `/api/v1/providers` | provedores de busca configurados |
| `GET` | `/api/v1/search` | busca web; `q`, `limit`, `provider`, `region`, `safe_search`, `hybrid` |
| `GET` | `/api/v1/find` | busca full-text local; `q`, `limit`, `offset` (503 se o índice estiver desabilitado) |
| `GET` | `/api/v1/pages` | páginas crawleadas; filtros `url` (substring), `status`, `limit`, `offset` |
| `GET` | `/api/v1/search-results` | resultados de busca persistidos; filtros `q`, `provider`, `limit`, `offset` |
| `POST` | `/api/v1/jobs` | cria job de crawl: `{"urls":[...],"depth":N,"max_pages":N}` |
| `GET` | `/api/v1/jobs` | lista jobs, mais recentes primeiro |
| `GET` | `/api/v1/jobs/{id}` | status, contadores e timestamps do job |
| `DELETE` | `/api/v1/jobs/{id}` | solicita cancelamento; jobs finalizados são idempotentes |

Jobs aceitam até 10 seeds, `depth` de 0 a 10 e `max_pages` de 1 a 500 (defaults
vêm de `crawl.max_depth`/`crawl.max_pages`, com clamp nos limites). Os estados
são `queued`, `running`, `succeeded`, `failed` e `canceled`. `api.max_jobs`
limita a retenção em memória (jobs finalizados mais antigos são descartados) e
`api.max_concurrent_jobs` limita a execução simultânea; ao atingir o limite sem
jobs finalizados para descartar, a API responde `429` com `Retry-After`. As
páginas ficam disponíveis em `/api/v1/pages` e, quando o índice está habilitado,
em `/api/v1/find`.

Erros são JSON no formato `{"error":"..."}` com status `400` (validação), `401`
(auth), `404`, `405`, `429` (limite de jobs), `502`/`503` (todos os provedores
falharam/bloquearam ou índice indisponível) e `500` (falha interna, sem detalhes
sensíveis). Requisições são logadas com `X-Request-Id`, respostas usam
`Cache-Control: no-store` e o corpo de `POST /jobs` é limitado a 64 KiB.

Por segurança, a API escuta em loopback por padrão. Se você apontar `api.addr`
para uma interface externa, defina um token e coloque a API atrás de TLS/reverse
proxy; o servidor emite um warning ao iniciar nesse cenário sem autenticação.

## Plugins

O sistema de plugins roda **fora de processo**: cada plugin é um executável
qualquer (Python, Go, Node, …) que conversa com o RDKrawler por um protocolo
**JSON-RPC delimitado por linha em stdin/stdout**. Isso evita as limitações do
`go plugin` (`.so`, sem suporte a Windows) e permite escrever plugins em
qualquer linguagem. Dois tipos são suportados:

- `provider`: implementa `search.Provider` e passa a ser resolvido por nome em
  `search --provider <nome>` e em `/api/v1/search?provider=<nome>`.
- `extractor`: implementa `crawl.FullEnricher` e enriquece o crawl (título,
  descrição, texto, metadata, links), com o sidecar tendo precedência quando
  habilitado.

Configuração (`rdkrawler.yaml`):

```yaml
plugins:
  - name: stub-provider
    command: python3
    args: ["/caminho/para/stub_plugin.py", "--kind", "provider"]
    kind: provider          # ou "extractor"
    # env: {MINHA_VAR: "1"} # variáveis extras passadas ao processo do plugin
```

Um plugin responde a estes métodos (um objeto JSON por linha):

| Método | `params` | `result` |
|---|---|---|
| `init` | `{"config": {...}}` | `null` |
| `name` | (nenhum) | `"stub-provider"` |
| `kind` | (nenhum) | `"provider"` ou `"extractor"` |
| `search` | `{"terms","limit","region","safe_search"}` | `[{query,rank,title,url,snippet,fetched_at}]` |
| `extract` | `{"page_url","html"}` | `{title,description,text,metadata,links}` |
| `shutdown` | (nenhum) | `null` |

Requisições levam `{"id":N,"method":...,"params":...}`; respostas levam
`{"id":N,"result":...}` ou `{"id":N,"error":"mensagem"}`. Há um exemplo completo
em `internal/plugin/testdata/stub_plugin.py`. Plugins que falham ao carregar são
logados e ignorados (não derrubam o comando). `rdkrawler plugin list` mostra os
plugins carregados.

## Busca híbrida (web + índice local)

`search --hybrid` (e `/api/v1/search?hybrid=1`) consulta o índice full-text
local com os mesmos termos e combina os hits com os resultados web via
`search.HybridRank`: os hits locais recebem boost (aparecem primeiro, pois
carregam o sinal de relevância BM25), seguidos dos resultados web ainda não
cobertos. Tudo é deduplicado por URL normalizada e renumerado a partir de 1;
quando uma URL aparece nas duas listas, o hit local vence. Se o índice estiver
desabilitado, a busca híbrida simplesmente retorna os resultados web.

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
