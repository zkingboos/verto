# Verto — documento de design

**Data:** 2026-12-30 · **Status:** em revisão (builder check feito; 3 decisões com o dono)
**Repo:** zkingboos/verto · **Stack:** Go · **Mock da UI:** `docs/mock/verto-ui-mock.html`

## Intenção e porquê

Verto é uma ferramenta de deploy **leve, estilo ArgoCD, mas muito menor**, centrada no GitHub. O dono hoje sofre com:

1. **Cerimônia de rede/credencial por projeto** — cada deploy precisa de runner alcançando o apiserver: ACL do Tailscale (`tag:ci`), kubeconfig em secret por repo, workflow próprio por app. Por isso os deploys foram parar num repo de infra monolítico.
2. **Peso do ArgoCD** — ~1,5 GB+ de RAM (controller + repo-server + redis + dex + server) em k3s sem folga, e um modelo próprio (Applications, sync waves, hooks) que exigiria aprender uma tecnologia nova só para manter deploys.
3. **Falta de separação por app** — receitas de deploy amontoadas no repo de infra em vez de pertencerem a cada aplicação.

Verto resolve os três: **onboard de um app novo = instalar o GitHub App (uma vez, por org) + escrever um `deploy.yaml` puro de kubectl**; **agent por cluster que liga pra fora** (zero porta de entrada, zero ACL, zero kubeconfig em Actions); **central fora dos clusters gerenciados** (a ferramenta de recuperação não pode morrer com o cluster que ela recupera).

## Metas / Não-metas / Anti-metas

**Metas (v1)**
- Onboard de app novo em minutos, sem Actions novo obrigatório, sem secret de kubeconfig, sem ACL. Máximo de automação com o mínimo de configuração.
- Multi-cluster real (cluster01–04, e novos) com um agent por cluster.
- **Workspaces (multi-tenant leve): workspace = empresa → presa a 1 cluster**, com namespace(s) próprio(s). Apps dentro do workspace, cada um com N ambientes criáveis (production, testing, …); **a UI só mostra os recursos do workspace aberto** — nenhum serviço de outro namespace aparece — e **serviços compartilhados** (ex.: CloudNativePG, Redis) são visíveis e flagados como `compartilhado`; domínio **wildcard por ambiente** (herdado do workspace); **URL gerada automaticamente por deployment** — o frontend aponta pro POST da URL do backend sem disparar deploy do backend.
- Ambientes de primeira classe: `staging` (auto no merge) e `produção` (manual, approve no GitHub Environment) — e quaisquer outros que o dono criar.
- Rollback git-native: reverter o PR → build → POST → redeploy. Sem mecanismo especial.
- Painel web fetch-in-time (polling 5s) — apps, clusters, inventário de secrets. Não precisa ser 100% tempo real.
- Footprint mínimo: um binário (`verto serve` central / `verto agent` cluster), dezenas de MB de RAM.
- Deploy só com testes unitários verdes (porte obrigatório pra staging).

**Não-metas (v1)**
- Gerenciar **valores** de secrets (kubeseal continua sendo a casa; painel mostra só inventário + histórico de commits).
- Helm/templating de manifests — **kubectl puro, sem Helm** (regra do dono).
- Loop de sync contínuo estilo GitOps/ArgoCD (Verto é push-driven por eventos de deploy).
- WebSocket, métricas em tempo real, dashboards de observabilidade.
- RBAC multi-tenant fino — login GitHub OAuth; operador único = admin (o isolamento por workspace é estrutural: namespace próprio + RLS no banco da central, não papéis por usuário).
- Automação da Cloudflare via API (DNS/proxy permanece manual como hoje; v2 opcional).
- Deploy a partir do webhook do GitHub App como fluxo principal (fica como opção para repos intocáveis; o fluxo principal é o POST do Actions).
- "Mover deployment entre clusters" como feature dedicada — trocar o realm/cluster do ambiente **é** o movimento; o job novo aplica no destino e o dono remove o antigo quando quiser.

**Anti-metas (o que tornaria isso um fracasso)**
- Virar um "ArgoCD menor mas completo" (config explosion, CRDs, controllers novos).
- Exigir qualquer porta de entrada nos clusters gerenciados.
- SQL direto no código Go fora de migrations/queries sqlc (doutrina do dono).

## Restrições e decisões fechadas

| Decisão | Valor | Fonte |
|---|---|---|
| Linguagem | Go, arquitetura modular estilo keffa (domain/app/infra/api/worker), chi como router | dono ("golang mesmo", molde keffa) + minha call (chi) |
| Banco / queries | `db/migrations/*.sql` (goose, embedded no binário, `goose up` no boot com advisory lock) + `db/query/*.sql` → `sqlc generate`. **Zero SQL direto no Go** | dono ("utilize sqlc para as migrations") + doutrina do dono |
| UI | Render server-side com `templ` (ou `html/template`), CSS próprio, zero Node/WASM, polling 5s | dono (frontend dentro do backend, fetch-in-time) |
| Secrets | Continuam **kubeseal/SealedSecrets no git**; Verto não toca valores; histórico = commits | dono |
| Approve de produção | **GitHub Environment** (como hoje no deploy.yml) — o POST de produção só acontece dentro do job, após o clique | dono |
| Autenticação do POST | Token Bearer **por app**, escopado àquele app+ambiente, revogável na UI, no header (nunca na URL). Sem HMAC manual para o POST (token já autentica); HMAC `X-Hub-Signature-256` nativo do GitHub só se o webhook for usado | dono (token por app) + refinamento meu |
| Central | **Fora dos clusters gerenciados** — VM pequena (central + Postgres + systemd). Stateless por dentro (2 instâncias apontando pro mesmo Postgres escalam depois) | minha recomendação, aceita |
| Backup | Postgres na VM com **WAL shipping → Garage (S3 do dono) + PITR**; restauração = subir Postgres apontando pro mesmo backup, em qualquer lugar | alinhado (Garage é o cdn do dono) |
| Conectividade do agent | **Outbound only** (long-poll HTTPS na central). Nenhuma porta de entrada no cluster | requisito do dono |
| Multi-réplica da central | Active-active sem eleição: Postgres é a verdade; jobs reclamados com `FOR UPDATE SKIP LOCKED`; webhook dedupeado por delivery ID (constraint única) | design |
| Imagens | O Verto nunca baixa imagem — kubelet puxa de `registry.example.com`; agent garante `imagePullSecret` no bootstrap (ou `registries.yaml` no k3s, alternativa) | design |
| Dev local | **k3d** (k3s em Docker) aprovado; testcontainers com **tmpfs na RAM**; **s3mock** (não MinIO) para S3 | dono |
| Testes | Unitários **obrigatórios** para passar pra staging; integração com testcontainers (Postgres tmpfs, módulo k3s, s3mock tmpfs); Contents API testada com `httptest` | dono |
| Nome | **Verto** — latim "eu transformo"; sem colisão com comandos Linux/k8s | dono |
| Cluster view | Módulo opcional, read-only: nodes, workloads por namespace, rollouts, eventos. Polling 5–15s | dono |
| Realms e ambientes | Um **realm por cluster**; ambiente = app × realm (criável: production, testing, …); domínio wildcard por realm; URL de cada deployment gerada automaticamente (`<deploy>.<wildcard>`) | dono (feedback do mock, 2026-12-30) |
| Multi-tenant | **Workspace** (empresa) → presa a 1 cluster + namespaces próprios (`<workspace>-<ambiente>`); apps por workspace; UI isolada por workspace; serviços compartilhados (CNPG, Redis) flagados | dono (2026-12-31) |
| UI visual | Estilo **Cloudflare**: sidebar escura, conteúdo claro, cards brancos, accent laranja; mobile-first (dono usa o celular) | dono (2026-12-31) |
| Saúde & logs | v1: health por deployment (pods prontos, restarts, CPU/RAM, probes, eventos) + **logs de container** — atual **e anterior**, revisões antigas, follow — via agent | dono (2026-12-31) |
| Banco/cache do workspace | v1: **solto, catalogado** como serviço compartilhado (Verto lista, monitora e injeta a connection string como secret); **receitas 1-clique** (CloudNativePG/Redis gerados pela central) = v2 | minha recomendação (brainstorming) — **pendente do dono** |
| RLS | Postgres da central com **Row-Level Security por `workspace_id`**: toda query escopada; nem um bug de filtro vaza dados de outro workspace | direção do dono (2026-12-31); detalhes com o builder |
| Agent dual-mode | O agent serve como **RPC (health/logs/exec) e operator ao mesmo tempo** — central perde conexão com o cluster, o agent continua operando e sincroniza ao voltar | direção do dono (2026-12-31) — "pensar depois", mas já no desenho; v2+ |
| Secrets e domínios | Vivos **dentro do app**, não no nível do namespace/workspace; o workspace guarda só wildcard base e serviços compartilhados | dono (2026-12-31, 2ª rodada do mock) |
| Ambiente = valores | A receita é **uma**; entre ambientes mudam só os **valores das variáveis**; promoção **somente pelo GitHub** — a UI redireciona, não implementa promote | dono (2026-12-31, 2ª rodada do mock) |
| Variáveis Next.js | **Runtime, não build-time**: padrão env.js (arquivo gerado no boot do container a partir das env do pod, lido pelo bundle antes do JS) — `NEXT_PUBLIC_*` sai do Actions (ambiente descentralizado) e rollback deixa de exigir rebuild | dono + padrão recomendado por mim |
| Provisionamento gerenciado | Por ambiente: **Postgres** (banco + usuário), **Redis** (usuário ACL + senha, chaves prefixadas), **Garage/S3** (bucket + chaves escopadas); placeholders `%VERTO_*%` resolvidos no deploy; **deletar o ambiente apaga os dados** (backup prévio); credenciais admin dos serviços configuradas **uma vez** na central | dono ("tenho que configurar internamente") · fases: v1 Postgres + Redis, v2 Garage — **minha recomendação, pendente do dono** |
| Ambientes na UI | **Cada ambiente é um painel próprio** (workspace → app → ambiente), não uma coluna/lote misturado; o painel do ambiente tem: visão geral, domínios, acesso, variáveis, secrets, dados provisionados, métricas, deployments e remoção | dono (2026-12-31, 4ª rodada do mock) |
| Domínios por ambiente | Configurados **por ambiente**, com **confirmação antes de aplicar** (DNS + TLS); não exigem subdomínio — domínio custom por ambiente (ex.: staging e produção em domínios distintos); regras por host **e/ou path** (ex.: `/api` → backend, ou `app.dominio`) | dono |
| Acesso por ambiente | Ambientes críticos: **Cloudflare Access** (API: app + policy; login GitHub/Google/OTP/passkey via IdP); ambientes calmos: **OTP por email** ou pública; token da API Cloudflare configurado uma vez na central (Integrações) | dono |
| Integrações automáticas | GlitchTip/Sentry, S3 (Garage) e VictoriaMetrics são **provisionados automaticamente** na criação do workspace/ambiente (com confirmação) — **sem aba de ativação manual**; a Verto configura o que o projeto precisa | dono (2026-12-31, 5ª rodada do mock) |
| Domínios fora do GitHub | O `deploy.yml` fica **só com build + push + POST**; o domínio é do **ambiente no Verto** (Ingress criado/patchado no apply). Wildcard gera a URL **sem configuração**; domínio custom = 1 campo + confirmação (DNS manual na Cloudflare hoje; criação via API = opcional v2) | dono (pergunta) + minha resposta |
| Serviços compartilhados únicos | **Um** Postgres, **um** Redis e **um** S3 por workspace — não um serviço novo por pod/app; o provisionamento por ambiente (banco+usuário, ACL user, bucket) acontece **dentro do mesmo serviço** | dono |
| Métricas por métrica | Gráficos **expansíveis por métrica** (cada uma com sua consulta/config — ex.: tempo de resposta por query), via VictoriaMetrics (API Prometheus do VM) | dono |
| Navegadores embutidos | **Navegador** para PostgreSQL (console SQL), Redis (chaves/valores) e S3 (buckets/objetos) — usando as credenciais já configuradas na central | dono |
| Mapa de dependências | Grafo "pwa → api → PostgreSQL/Redis" via `depends_on` na receita **ou inferido** das variáveis que apontam pra outros serviços; visualizável no tenant | dono |
| Confirmações | **Toda criação (workspace, app, ambiente) e toda remoção pedem confirmação** (resumo do que será feito + botão confirmar); remoção de ambiente apaga dados provisionados (com backup prévio) | dono |

## Arquitetura

```
                 ┌────────────────────────────────┐
                 │            GITHUB              │
                 │  App org-wide · 1 webhook      │
                 │  Actions: build+push imagem    │
                 │  prod: Environment → approve   │
                 └────┬─────────────────────┬─────┘
        webhook       │                     │  POST + Bearer token
        (opcional)    │                     │  (token por app)
                      ▼                     ▼
┌───────────────────────────────────────────────────────────┐
│         VM FORA DOS CLUSTERS    ◄─── Cloudflare           │
│                                                           │
│   ┌───────────────────┐         ┌───────────────────┐     │
│   │  CENTRAL (Go)     │◄───────►│  POSTGRES do tool │     │
│   │  API + UI, 1 bin  │         │  jobs/apps/audit  │     │
│   └────────┬──────────┘         └────────┬──────────┘     │
│            │ systemd (HA v1)             │ WAL + backup   │
└────────────┼─────────────────────────────┼────────────────┘
             │                             ▼
             │                      ┌────────────┐
             │                      │   GARAGE   │  restauração
             │                      │  (S3 seu)  │  PITR
             │                      └────────────┘
             │ long-poll outbound — zero porta de entrada no cluster
             ▼
┌─────────────── CLUSTERS K3S (1..N) ───────────────────────┐
│  ┌─────────┐   ┌─────────┐           ┌─────────┐          │
│  │  AGENT  │   │  AGENT  │    ...    │  AGENT  │          │
│  └────┬────┘   └────┬────┘           └────┬────┘          │
│       │ kubectl puro (apply / set image)  │               │
│       ▼                                   │               │
│  apps staging/prod, ingress por ambiente  │               │
│  ingress ◄── Cloudflare   kubelet puxa ───┘               │
│                            └─► registry.example.com         │
└───────────────────────────────────────────────────────────┘
```

### Fluxo de um deploy (staging, automático)

1. Push na `main` → Actions do repo builda e pusha a imagem (`registry.example.com/acme/app:SHA`), com **testes unitários obrigatórios** antes (`needs: test`).
2. Último passo do job: `curl` POST na central com `Authorization: Bearer <token-do-app>` (com `--retry 5 --retry-all-errors` para quedas curtas), payload: `{repo, env, image, sha, run_url, actor}`.
3. Central valida token→app→escopo, grava o job no Postgres (`202 Accepted`). **O job só é confirmado após persistir** — se a central estiver offline, o passo falha e o run fica vermelho para re-run (nada se perde, fica no histórico do Actions).
4. Agent do cluster-alvo (via realm do ambiente), já conectado (long-poll), puxa o job, aplica: `kubectl apply -f` dos manifests da receita + `set image` + `rollout status`.
5. Agent reporta estágios de volta (puxado → aplicando → rollout 1/2 → healthy); central persiste; UI mostra por polling.
6. Rollback = revert do PR → build → POST → redeploy. Nada especial.

### Fluxo de produção

Mesmo fluxo, mas o POST acontece dentro de um job marcado `environment: production` — ou seja, **só depois do approve no GitHub** (decisão do dono). A central não tem lógica de approval na v1.

### Como funciona o deploy na prática (o que você configura)

**Você escreve 3 coisas no repo do app:**

1. **`deploy.yaml`** (na raiz ou em `deploy/`) — a receita:
   ```yaml
   app: backend
   image: registry.example.com/acme/backend
   manifests: deploy/          # diretório com YAMLs puros de kubectl
   environments:
     staging:
       workspace: empresa-a
       mode: auto
     producao:
       workspace: empresa-a
       mode: manual
   ```

2. **`deploy/`** — manifests kubectl puros (Deployment, Service, etc.). Sem Helm, sem templates. Exemplo mínimo:
   ```yaml
   # deploy/deployment.yaml
   apiVersion: apps/v1
   kind: Deployment
   metadata:
     name: api
   spec:
     replicas: 2
     template:
       spec:
         containers:
         - name: api
           image: registry.example.com/acme/backend:latest  # Verto substitui pela SHA
           ports:
           - containerPort: 8080
   ---
   # deploy/service.yaml
   apiVersion: v1
   kind: Service
   metadata:
     name: api
   spec:
     selector:
       app: api
     ports:
     - port: 80
       targetPort: 8080
   ```

3. **`.github/workflows/deploy.yml`** — o workflow que builda, testa, pusha a imagem e faz POST pra Verto:
   ```yaml
   name: deploy
   on:
     push:
       branches: [main]
   jobs:
     test:
       runs-on: ubuntu-latest
       steps:
       - uses: actions/checkout@v4
       - run: go test ./...
     build-and-deploy:
       needs: test
       runs-on: ubuntu-latest
       steps:
       - uses: actions/checkout@v4
       - run: docker build -t registry.example.com/acme/backend:${{ github.sha }} .
       - run: docker push registry.example.com/acme/backend:${{ github.sha }}
       - run: |
           curl -X POST https://verto.example.com/api/deploy \
             -H "Authorization: Bearer ${{ secrets.VERTO_TOKEN }}" \
             -d '{"env":"staging","image":"registry.example.com/acme/backend:${{ github.sha }}","sha":"${{ github.sha }}"}'
   ```

**A Verto faz o resto automaticamente:**

- Lê o `deploy.yaml` via Contents API (sem clone, sem disco)
- Aplica os manifests do diretório `deploy/` no cluster certo
- Substitui a imagem `:latest` pela SHA do commit
- Cria/patcha o Ingress com a URL gerada do wildcard (ou o domínio custom que você configurou)
- Injeta as variáveis do ambiente (`%VERTO_DATABASE%` → connection string real, etc.)
- Provisiona banco, Redis e bucket automaticamente (se o app declarar dependência)
- Reporta progresso de volta (build → webhook → fila → agent → rollout → healthy)

**O que você NÃO precisa configurar:**

- Ingress (Verto cria automaticamente com a URL do wildcard)
- Secrets do banco/Redis/S3 (Verto provisiona e injeta)
- DNS (você cria o registro na Cloudflare uma vez; a URL do wildcard funciona sem config)
- kubeconfig em Actions (o agent liga pra fora, zero porta de entrada)
- ACL de rede por deploy (o agent já está conectado)

**Onboard de um app novo (passo a passo):**

1. Crie o workspace na UI (nome, cluster, wildcard)
2. Crie o app na UI (nome, repo, path da receita)
3. Escreva o `deploy.yaml` e os manifests no repo
4. Escreva o `deploy.yml` do GitHub Actions
5. Gere o token na UI e configure como secret do repo (`VERTO_TOKEN`)
6. Faça push → o workflow builda, testa, pusha a imagem e faz POST
7. A Verto aplica no cluster e mostra o progresso na UI

**Promoção entre ambientes:** só via GitHub — você faz o merge/release e o workflow faz POST pro ambiente certo. A Verto não implementa "promover"; ela só aplica o que o POST mandar.

### Recuperação com servidor offline (3 camadas)

- **Central offline no POST:** curl falha → re-run do workflow (fica no histórico). Retry curto embutido no curl.
- **Job aceito, agent offline:** job fica `pending` no Postgres; agent reconecta com backoff e drena a fila. Apply idempotente (set image) — reexecutar não quebra.
- **Central fora por horas:** clusters seguem rodando o que já está no ar; ao voltar, fila é drenada. Webhook do GitHub (se usado) é redeliverado pelo GitHub; dedupe por delivery ID cobre reenvios.

### GitHub App

- Instalada **uma vez por org** com "All repositories" — cobre repos novos automaticamente; webhook é um só por instalação (org-wide). Durante a migração, segunda instalação na conta pessoal para ler receitas do repo de infra.
- Permissões: `contents:read` (ler `deploy.yaml` via **Contents API** — sem clone, sem disco; ETag/`If-None-Match` para 304 barato), webhooks opcionais.
- Autenticação à API do GitHub via **installation tokens efêmeros** (nada de PAT armazenado).
- Login humano: **GitHub OAuth** (mesma App); qualquer usuário da org = admin (operador único na v1).

### Receita (`deploy.yaml`) — kubectl puro, sem Helm

Arquivo pequeno no repo do app (caminho configurável: `repo + path`, default `<repo>/deploy.yaml` na raiz). O Verto lê via Contents API no momento do deploy e aplica. Conceitos: **app → N ambientes → cada ambiente = realm + namespace + modo (auto/manual)**; cada deployment listado nos manifests ganha automaticamente a URL `<deploy>.<wildcard-do-realm>` (Ingress criado/patchado pelo Verto).

Sketch (formato exato fica pro builder, mas o mínimo é):

```yaml
app: backend
repo: acme/backend      # onde está o deploy.yaml (default: o próprio repo)
image: registry.example.com/acme/backend
manifests: deploy/                        # diretório com YAMLs puros de kubectl
environments:
  staging:
    workspace: empresa-a                  # workspace = cluster01 + wildcard *.acme.example.com
    namespace: empresa-a-staging          # default: <workspace>-<ambiente>
    mode: auto                            # deploy no POST
  producao:
    workspace: empresa-a
    namespace: empresa-a-producao
    mode: manual                          # POST só após approve no GitHub
```

Durante a migração, a receita pode apontar para o repo de infra (repo+path configuráveis) e cada app migra pro próprio repo no ritmo que o dono quiser. o repo de infra volta a ser só infraestrutura de cluster (ingress base, monitoring, CNPG).

## Modelo de dados (sketch — detalhes com o builder)

- `workspaces` (nome, cluster, wildcard base de domínio) — a unidade de isolamento; namespace padrão derivado (`<workspace>-<ambiente>`)
- `apps` (workspace_id, nome, repo, path da receita, imagem base)
- `environments` (app_id, nome, workspace_id, namespace, modo) — criáveis pelo dono
- `shared_services` (workspace_id, tipo: banco/cache/…, fonte: `solto` | `receita`, status) — CNPG, Redis etc., visíveis só no workspace
- **RLS** em todas as tabelas escopadas por `workspace_id` — a central nunca cruza workspaces, nem por bug de filtro
- `deploy_tokens` (app_id, hash do token, escopo, criado/revogado)
- `deploys` (app_id, env, sha, image, estado: pending→claimed→running→done/failed, run_url, actor, timestamps) — fila com `FOR UPDATE SKIP LOCKED`
- `deploy_events` (deploy_id, estágio, detalhe, ts) — alimenta a timeline da UI
- `agents` (cluster/realm, versão, last_seen, fila retida)
- `deployments` + `pods` (inventário **vivo** por ambiente, lido do cluster via agent — alimenta Saúde, painéis de deployment/pod e logs; estado no ar é fonte de verdade, receita é intenção)
- `env_values` (ambiente_id, chave, valor) — a receita é uma; o ambiente é o conjunto de valores
- `managed_resources` (ambiente_id, tipo: pg_db/redis_user/s3_bucket, ref, secret_ref) — recursos criados pela Verto por ambiente; teardown do ambiente remove (com backup prévio)
- `integrations` (workspace_id, tipo: victoria_metrics/glitchtip/cloudflare_access, config) — provisionadas automaticamente na criação (sem ativação manual)
- `access_policies` (ambiente_id, provider: cf_access/otp/public, policy_id, idp) — proteção por ambiente via Cloudflare Access API
- `dependencies` (app/ambiente, depende_de) — `depends_on` na receita ou inferido das variáveis; alimenta o mapa de dependências
- `webhook_deliveries` (delivery_id único — dedupe)
- `audit_log` (mudanças de configuração; leituras sensíveis quando existirem)
- `users` (GitHub id, login)

## Segurança

- Token Bearer **por app**, mapeado server-side: só altera o deploy daquele app/ambiente; revogável na UI; guardado como Actions secret do repo no onboard.
- Token **por cluster/realm** para o agent (long-poll + status); agent só atua no próprio cluster (kubeconfig in-cluster, ServiceAccount com RBAC: read-only cluster-wide para a view de clusters + escrita restrita aos namespaces das receitas).
- Central exposta via Cloudflare (proxy + TLS) atrás de login GitHub; API do agent em rota separada autenticada por token.
- Secrets: nunca atravessam o Verto. Painel = inventário + link de commit; "reveal" de valor lido do cluster fica explicitamente fora da v1.
- **Exceção — provisionamento gerenciado:** credenciais que a própria Verto gera (usuário/senha do banco, ACL do Redis, chaves do Garage) são criadas pela central, guardadas no Postgres da central (RLS por workspace) e injetadas como **Secret nativa** no namespace do ambiente — não passam pelo kubeseal porque não são autoradas por humano. SealedSecrets continuam sendo a casa das secrets de verdade do app.
- Sem kubeconfig em secret de Actions, sem ACL de rede por deploy — o desenho elimina a classe de problema.
- **Acesso dos usuários (ambientes críticos):** Cloudflare Zero Trust **Access** via API (token configurado uma vez na central) — a Verto cria o app Access e as policies por ambiente; login via IdP **GitHub/Google** (OAuth do próprio Cloudflare), **OTP por email** ou passkey; ambientes calmos podem usar OTP ou ser públicos. Sem Access: nada de porta nova — o Cloudflare já está na frente de tudo.
- **Métricas:** VictoriaMetrics é compatível com a **API HTTP do Prometheus** (`/api/v1/query_range`, PromQL) — a Verto consulta direto, sem Prometheus no meio (Grafana também conecta).
- **Erros:** GlitchTip (compatível com protocolo Sentry) — DSN injetado por ambiente via env; opt-in por workspace.
- **Confirmações:** toda criação (workspace/app/ambiente/domínio) e toda remoção (ambiente e seus dados) exige confirmação explícita na UI antes de aplicar.
- **Navegadores embutidos** (PostgreSQL, Redis, S3) usam as credenciais já configuradas na central; no PostgreSQL, o navegador usa o usuário do ambiente (não o superuser) — escrita só onde a policy permitir.

## UI (mock: `docs/mock/verto-ui-mock.html`)

Estilo **Cloudflare** (escolha do dono): sidebar escura, conteúdo claro, cards brancos, accent laranja; mobile-first. Server-rendered (templ), polling 5s, zero WebSocket. **Tudo por tenant — secrets, domínios, saúde e logs não têm visão geral global; só existem dentro do workspace aberto.** Navegação:

1. **Global (sidebar):** Workspaces · Clusters (agents + adicionar novo operator) · Login (GitHub OAuth).
2. **Workspace (abas do tenant):** **Apps** (cards mínimos — só nome e nº de ambientes; **nenhuma informação antes do clique**) · **Saúde** (mapa de dependências + deployments do tenant + eventos) · **Compartilhados** (um Postgres, um Redis, um S3 por workspace — cada um abre painel próprio). **Sem aba de integrações** — GlitchTip, S3 e VictoriaMetrics são provisionados automaticamente na criação.
3. **App (painel próprio, abre no clique):** lista de **ambientes** (cada um abre o próprio painel) + criação de ambiente **com confirmação** (resumo: cluster, namespaces, dados provisionados).
4. **Ambiente (painel próprio):** visão geral (SHA, URL, timeline do deploy ao vivo, **promoção só via GitHub** — redireciona); **domínios** (1 campo + confirmação; wildcard automático, custom opcional); **acesso** (Cloudflare Access GitHub/Google | OTP por email | pública); **variáveis** (valores deste ambiente; `%VERTO_*%` resolvidos; `NEXT_PUBLIC_*` runtime via env.js); **secrets**; **dados provisionados** (banco, Redis, bucket — removidos junto); **métricas com gráfico por métrica** (VictoriaMetrics/PromQL — ex.: tempo de resposta por query); deployments clicáveis; **remoção com confirmação** (apaga dados, backup prévio).
5. **Deployment (configuração própria):** imagem, réplicas/estratégia, recursos, portas, probes, secrets injetadas, URL; pods clicáveis; revisões antigas com logs.
6. **Pod (painel próprio):** node/ip/idade/restarts/recursos, **logs do container (atual e anterior/crash, follow ao vivo)** e eventos — tudo via agent (RPC).
7. **Serviço compartilhado (painel próprio):** configuração + métricas + provisionamento por ambiente (banco+usuário / ACL user / bucket) + **navegador embutido** (PostgreSQL: console SQL; Redis: chaves e valores; S3: buckets e objetos).

## Testes (porte obrigatório)

- **Unitários: sempre**, gate para staging — o job de deploy só roda com `needs: test` verde; CI do próprio Verto idem.
- **Integração (testcontainers, tudo com tmpfs na RAM):**
  - `modules/postgres` (tmpfs) — migrations, queries sqlc, disputa de jobs `SKIP LOCKED`;
  - `modules/k3s` — agent de verdade: apply, set image, rollout, status (fallback: k3d de longa vida se o módulo pesar);
  - **s3mock** (tmpfs, Adobe — escolha do dono no lugar do MinIO) — caminho de WAL/backup S3;
  - `httptest.Server` — cliente da Contents API (incluindo ETag/304).
- **Dev local (fases):**
  - Fase 0: `docker compose` (Postgres) + `go run` central/agent no host + cluster k3d `dev` + `simulate-deploy.sh` (curl com Bearer). `RecipeSource` plugável: `file://` no dev, Contents API em prod.
  - Fase 1: imagens geradas, agent dentro de **dois** clusters k3d (`dev-a`, `dev-b`), central no host — prova outbound, long-poll, fila e multi-cluster.
  - Fase 2: GitHub App real + tunnel cloudflared (webhook público sem expor porta).
  - Produção: VM pequena (central + Postgres + systemd) fora dos clusters; agents em cluster01–04.

## Resoluções do builder check (2026-12-30)

Correção de contexto: **não existe ArgoCD instalado hoje** (o hardware não comporta) — não há nada a remover; o fluxo atual é Actions puro. Sem dual-running: o `deploy.yml` de cada app é reescrito no onboard (build + test + POST), uma vez.

- **Concorrência por ambiente:** fila FIFO por (app, ambiente). POST novo marca jobs pendentes anteriores do mesmo par como `superseded`; rollout em execução termina antes do próximo aplicar.
- **Inventário de secrets:** fonte = **cluster** (agent lê nomes + chaves, read-only — sempre fiel ao que está no ar). Link de commit quando a receita conhece repo/path (Commits API por path); senão, timestamp do recurso.
- **View de Clusters:** entra na v1. Agent com RBAC **read-only cluster-wide** (get/list de nodes, pods, deployments, events) + escrita restrita aos namespaces das receitas.
- **Bootstrap:** instalar o agent = 1 comando com token emitido na UI; credencial do `registry.example.com` informada no registro do cluster (imagePullSecret criado pelo agent, ou `registries.yaml` manual); namespace/SA faltantes da receita são criados pelo agent.
- **GitHub App:** criada na Fase 2 pelo dono (precisa admin da org); private key `.pem` na VM (arquivo 600, fora do git); instalações: org do cliente + conta pessoal (receitas do repo de infra durante a migração).
- **Caminhos de deploy pela UI (proposta — aguardando o dono):** rollback/retry = redeploy de um SHA que **já rodou** naquele ambiente (imagem já existe no registry; sem re-approve); SHA novo em produção = **somente** via POST pós-approve no GitHub Environment.
- **VM/host/bucket da central em produção:** decisão do dono, não bloqueia Fases 0–2 (Fase 0/1 é k3d local).

## O que fica para o builder decidir

- Nomes/estrutura exata de pacotes (`cmd/central`, `cmd/agent`, `internal/...`), versão de Go, timeouts do long-poll, formato final do `deploy.yaml` (superset do sketch acima) e como a receita renderiza/patcha Deployment+Service+Ingress.
- Assinatura exata das rotas da API (deploy, agent poll/status, auth, admin), migração goose nº 1, layout do docker compose de dev.
- Detalhes do RBAC/ServiceAccount do agent e do bootstrap do `imagePullSecret`.

## Log de decisões do dono (ordem cronológica)

1. Secrets continuam kubeseal/git — histórico grátis via commits.
2. A dor real é a cerimônia GitHub↔cluster + falta de hardware para ArgoCD + apps amontoados no infra.
3. Receita apontável (`repo + path`), não hardcodada.
4. Sem Helm — manifests puros de kubectl.
5. Deploy via **POST do Actions** (com token por app, no header) como fluxo principal; webhook como opção.
6. Approve de produção permanece no GitHub (Environment).
7. Ler repos via Contents API (sem clone/disco).
8. Banco: Postgres na VM **fora dos clusters** + WAL→Garage com PITR (não CNPG, não SaaS externo).
9. Imagens: kubelet puxa de `registry.example.com`; Verto só garante a autenticação (imagePullSecret/registries.yaml).
10. Go + sqlc (migrations goose) — doutrina do dono; chi + templ ficaram como minha call.
11. Local primeiro: k3d (k3s em Docker) aprovado; testcontainers com tmpfs; **s3mock** em vez de MinIO; unitários obrigatórios pra staging.
12. Nome: **Verto** (após 7 levas rejeitadas — regras aprendidas: nada de palavras de dicionário que colidam com comandos Linux/k8s, nada de mitologia, nada de PT funcional; nome único que vira marca).
13. Mock da UI aprovado para referência visual (servido via Tailscale durante o design).
14. Feedback do mock (2026-12-30): realms por cluster, ambientes customizáveis (testing, …), wildcard de domínio por realm com URL automática por deployment, tela de login GitHub; banner "mock estático" e notas explicativas removidos (ponytail).
15. Builder check: 8 perguntas — 5 resolvidas no documento (minha call), 2 com o dono (caminhos de deploy pela UI; piloto da v1) e 1 que pode esperar a fase de produção (VM/host/bucket da central).
16. Feedback do mock (2026-12-31): hierarquia **Workspace → apps → ambientes** (workspace presa a 1 cluster, namespaces próprios, UI não mostra serviço de outros namespaces), **serviços compartilhados** (CloudNativePG, Redis) visíveis e flagados, aba Clusters com **"adicionar novo operator"**, visual **estilo Cloudflare**, abas **Saúde** e **Logs** (container atual e anterior, revisões antigas).
17. Direções registradas (2026-12-31): agent **dual-mode RPC + operator** (sobrevive a queda de conexão com o cluster) e **RLS por workspace** no Postgres da central — "pensar depois", mas já no desenho. Banco/Redis dos workspaces: recomendo v1 **solto-catalogado** e receitas 1-clique na v2 (**aguardando o dono**).
18. Feedback do mock (2026-12-31, 2ª rodada): app **não mostra informação antes do clique** — painel próprio do aplicativo; **secrets, domínios e saúde só existem dentro do tenant** (sem visão geral global); **cada serviço/pod abre seu próprio painel de configuração** (deployment: receita aplicada; pod: info + logs atual/anterior; serviço compartilhado: config + pods).
19. Feedback do mock (2026-12-31, 3ª rodada): secrets e domínios **dentro do app** (não no namespace); **ambiente = valores das variáveis** (receita única) com promoção **só pelo GitHub** (UI redireciona); variáveis Next.js em **runtime** (sai do Actions, rollback sem rebuild); **provisionamento gerenciado** por ambiente — Postgres (banco+usuário), Redis (ACL user), Garage (bucket+chaves) — com `%VERTO_DATABASE%` resolvido no deploy, teardown apagando os dados e credenciais admin dos serviços configuradas uma vez na central.
20. Feedback do mock (2026-12-31, 4ª rodada): **acesso por ambiente** (Cloudflare Access p/ críticos — API + IdP GitHub/Google/OTP; OTP ou público p/ calmos); **ambientes como painéis próprios** (não misturados); **domínios por ambiente com confirmação** (custom, não só subdomínio — staging e produção em domínios distintos; regras host/path, ex.: `/api` → backend); **remoção de ambiente apaga dados com confirmação** (idem Redis/S3); **mapa de dependências** (pwa → api → PG/Redis, via `depends_on` ou inferido); **métricas via VictoriaMetrics** (API Prometheus do VM — PromQL); **GlitchTip/Sentry** (DSN por ambiente); **integrações opt-in** (nada ativo por padrão — a Verto configura o que o projeto precisa); **confirmação em toda criação** (workspace/app/ambiente).
21. Feedback do mock (2026-12-31, 5ª rodada): integrações (GlitchTip, S3, VictoriaMetrics) são **automáticas** — sem aba de ativação; **domínio fica fora do GitHub** (no ambiente do Verto; workflow só build+push+POST), configurado com 1 campo + confirmação; **um único serviço compartilhado por workspace** (PG, Redis, S3 — não um por pod); **métricas com gráfico expansível por métrica** (ex.: tempo de resposta por query); **navegadores embutidos** para PostgreSQL (console SQL), Redis (chaves) e S3 (objetos).
