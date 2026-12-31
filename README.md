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

Pré-requisitos: Docker, Go 1.26+, `sqlc`/`goose` em `~/go/bin` (opcional — só pra regenerar code).

```bash
./scripts/demo.sh
```

Isso sobe o Postgres, roda as migrations, cria um workspace/app/ambientes de exemplo (`verto seed`), sobe central + agent (em `dry-run`, sem cluster) e dispara um deploy simulado, mostrando a timeline até `done`.

Na mão, passo a passo:

```bash
docker compose up -d postgres
go build -o verto ./cmd/verto
./verto migrate
./verto seed                      # imprime VERTO_DEPLOY_TOKEN e VERTO_AGENT_TOKEN

VERTO_RECIPE_ROOT=deploy/example ./verto serve &          # central em :8080
VERTO_AGENT_TOKEN=<agent_token> VERTO_AGENT_DRY_RUN=true ./verto agent &   # agent

VERTO_DEPLOY_TOKEN=<deploy_token> ./scripts/simulate-deploy.sh staging meu-sha
curl localhost:8080/api/deploy/<deploy_id>                # estado + timeline
```

O `dry_run` do agent simula o rollout; apontar pra um cluster real (k3d) é a próxima fase — o caminho do kubectl (`apply` + `set image` + `rollout status`) já está implementado em `internal/agent/agent.go`.

## Layout do código

```
cmd/verto/          binário: serve | agent | migrate | seed
internal/
  config/           configuração via ambiente
  domain→deploy/    fila: token, receita (file://), serviço (claim SKIP LOCKED), job
  store/            code gerado pelo sqlc (db/query/*.sql → internal/store)
  api/              chi: POST /api/deploy, GET /api/deploy/{id}, agent poll/events, migrate
  agent/            long-poll + kubectl apply/set image/rollout + dry-run
db/
  schema.sql        schema canônico (lido pelo sqlc)
  migrations/       goose (embutido no binário, roda no boot)
  query/            queries sqlc
deploy/example/     receita + manifests de exemplo (dev)
docs/               design + mock da UI + auditoria de migração do acme
```

## Doutrina (igual ao acme)

- **Zero SQL direto no Go**: toda query passa por `sqlc` (`db/query/*.sql` → `sqlc generate`). Migrations via `goose`.
- **kubectl puro, sem Helm**: a receita é manifests YAML crus.
- **Agent outbound only**: nenhuma porta de entrada no cluster.

## Próximas fases (já no design)

1. UI server-rendered (templ) no estilo do mock — `docs/mock/verto-ui-mock.html`.
2. Apply real em k3d (dois clusters) em vez de dry-run.
3. Provisionamento gerenciado por ambiente (banco+usuário, Redis ACL, bucket S3).
4. Cloudflare Access por ambiente, métricas (VictoriaMetrics), GlitchTip.
5. Testes de integração com testcontainers (tmpfs) + CI.
6. Receita via Contents API do GitHub (hoje é `file://` em dev).
