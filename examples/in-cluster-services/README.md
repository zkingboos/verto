# In-Cluster Managed Data Services Bootstrap

These anonymized manifests bootstrap shared in-cluster data services (PostgreSQL, Valkey, and Garage S3) in the `verto-services` namespace so that a cluster's Verto Agent can provision per-environment databases, Redis ACL users, and S3 buckets over ClusterIP DNS — with **zero data-plane admin credentials stored in Verto Central**.

## Quick Start

1. Create the namespace:
   ```sh
   kubectl apply -f namespace.yaml
   ```
2. Copy `secrets.template.yaml` to a local untracked file, replace all `CHANGE_ME_*` placeholders with strong generated credentials, and apply it to the cluster:
   ```sh
   cp secrets.template.yaml secrets.local.yaml
   # Edit secrets.local.yaml with real generated passwords/tokens
   kubectl apply -f secrets.local.yaml
   ```
3. Deploy the in-cluster services:
   ```sh
   kubectl apply -f postgres.yaml
   kubectl apply -f redis.yaml
   kubectl apply -f garage.yaml
   ```
4. Register the in-cluster service providers in Verto Central under **Services** (`/settings/services`) with scope **In-Cluster**, bound to your cluster (e.g. `cluster-a`):
   - **PostgreSQL**: endpoint `postgres.verto-services.svc.cluster.local:5432`, secret ref `verto-services/verto-postgres-admin`
   - **Redis**: endpoint `redis.verto-services.svc.cluster.local:6379`, secret ref `verto-services/verto-redis-admin`
   - **S3 / Garage**: endpoint `http://garage.verto-services.svc.cluster.local:3900`, secret ref `verto-services/verto-garage-admin`

## Valkey (the `redis` service)

`redis.yaml` runs **Valkey 9.1** (the service, Secret and endpoint keep the `redis` name, and every Redis client works unchanged). The admin password is mandatory (`--requirepass`): per-environment ACL users only isolate anything when the `default` user is locked.

Two isolation modes are available, chosen per service provider (the *Isolation for new environments* field in **Services**) and switched per environment from the environment page:

- **Key prefix** (default): each environment's user is confined to keys and pub/sub channels under `<name>:` in database 0.
- **One logical database per environment** (Valkey 9.1+): the user is bound to its own database with the ACL rule `db=<id>` and keys are not prefixed. `REDIS_URL` ends in `/<id>`. The agent refuses to provision this on a server that cannot enforce it. The server's `databases` setting (default 16; database 0 stays with prefix-mode environments) is the ceiling, so raise it in `redis.yaml` (`--databases 64`) before enabling the mode for many environments.
