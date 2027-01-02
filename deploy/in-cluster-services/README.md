# In-Cluster Managed Data Services Bootstrap

These anonymized manifests bootstrap shared in-cluster data services (PostgreSQL, Redis, and Garage S3) in the `verto-services` namespace so that a cluster's Verto Agent can provision per-environment databases, Redis ACL users, and S3 buckets over ClusterIP DNS — with **zero data-plane admin credentials stored in Verto Central**.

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
