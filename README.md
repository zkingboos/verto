# Verto

Deploy leve, estilo ArgoCD mas muito menor, centrado no GitHub. Um binário Go com dois papéis: **`verto serve`** (a central, fora dos clusters) e **`verto agent`** (um por cluster, só faz conexão de saída). O CI do app faz build + push da imagem e um `POST` na central; o agent do cluster alvo reclama o job e aplica os manifests via kubectl.

> **Status: Fase 0 (esqueleto do motor).** O fluxo central→fila→agent→apply está implementado e provado localmente (dry-run). UI, provisionamento gerenciado, Cloudflare Access, métricas e apply real em k3d vêm nas próximas fases. Design completo em [`docs/superpowers/specs/2026-12-30-verto-design.md`](docs/superpowers/specs/2026-12-30-verto-design.md).

## Como roda o deploy

```
GitHub Actions (build + test + push imagem)
        │  POST /api/deploy  (Bearer token por app)
        ▼
┌─────────────────────────────┐
│  CENTRAL (verto serve)      │──► Postgres (fila, workspaces, apps, eventos)
│  chi + sqlc + goose         │
└──────────────┬──────────────┘
               │  long-poll outbound (o agent liga pra fora)
               ▼
┌─────────────────────────────┐
│  AGENT (verto agent)        │  cluster01..N
│  reclama job (SKIP LOCKED)  │
│  kubectl apply + set image  │
│  + rollout status           │
│  reporta estágios           │
└─────────────────────────────┘
```

## Rodar o demo local (Fase 0)

Pré-requisitos: Docker, Go 1.26+ (`sqlc`/`goose` em `~/go/bin` opcionais, só pra regenerar code).

```bash
./scripts/demo.sh
```

É um atalho pro teste de integração `TestDeployFlowEndToEnd`: sobe um Postgres
descartável (testcontainers), faz o seed como **fixture dentro do teste** (o
binário de produção não carrega dado de exemplo), sobe a central + um agent real
(em `dry-run`, sem cluster) e atravessa o deploy até `done`, mostrando a timeline.

O seed/dados de exemplo vivem em `internal/api/deploy_flow_test.go`. A criação de
workspace/app/token na mão vem com a UI/onboarding (próxima fase); por enquanto o
fluxo é exercitado pelo teste.

O `dry_run` do agent simula o rollout; apontar pra um cluster real (k3d) é a
próxima fase — o caminho do kubectl (`apply` + `set image` + `rollout status`) já
está implementado em `internal/agent/agent.go`.

## Layout do código

```
cmd/verto/          binário: serve | agent | migrate
internal/
  config/           configuração via ambiente
  deploy/           fila: token, receita (file://), serviço (claim SKIP LOCKED), job
  store/            code gerado pelo sqlc (db/query/*.sql → internal/store)
  api/              chi: POST /api/deploy, GET /api/deploy/{id}, agent poll/events, migrate
  agent/            long-poll + kubectl apply/set image/rollout + dry-run
db/
  schema.sql        schema canônico (lido pelo sqlc)
  migrations/       goose (embutido no binário, roda no boot)
  query/            queries sqlc
deploy/example/     receita + manifests de exemplo (dev)
docs/               design + mock da UI
```

## Doutrina

- **Zero SQL direto no Go**: toda query passa por `sqlc` (`db/query/*.sql` → `sqlc generate`). Migrations via `goose`.
- **kubectl puro, sem Helm**: a receita é manifests YAML crus.
- **Agent outbound only**: nenhuma porta de entrada no cluster.

## Próximas fases (já no design)

1. UI server-rendered (templ) no estilo do mock — `docs/mock/verto-ui-mock.html`.
2. Apply real em k3d (dois clusters) em vez de dry-run.
3. Provisionamento gerenciado por ambiente (banco+usuário, Redis ACL, bucket S3).
4. Cloudflare Access por ambiente, métricas (VictoriaMetrics), GlitchTip.
5. CI + ampliar testes de integração (testcontainers) — o teste do fluxo end-to-end já existe.
6. Receita via Contents API do GitHub (hoje é `file://` em dev).
