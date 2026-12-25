# CI/CD with Jenkins

This repository ships a Jenkins declarative pipeline that runs **test → build → deploy → smoke test**
on every build of `main`, using the Jenkins instance running in Docker on the host.

```
GitHub (main) ──► Jenkins (Docker, http://localhost:8081)
                     │
                     ├─ Test        go vet ./... + go test ./...        (app/)
                     ├─ Build       docker build -t user-api:1.0.<N>   + minikube image load
                     ├─ Deploy      helm upgrade user-api (image tag 1.0.<N>, Nacos config hook)
                     └─ Smoke       scripts/smoke-test.sh (API, Nacos, Prometheus, Grafana)
```

Only `main` is deployed; feature branches run **Test** and **Build image** only.

## Pipeline (`Jenkinsfile`)

| Stage | What it runs | Notes |
|---|---|---|
| Checkout | `checkout scm` | Pipeline is defined in SCM (`Jenkinsfile` at repo root). |
| Test | `cd app && go vet ./... && go test ./... -count=1 -v` | Uses the Go 1.26 toolchain in the Jenkins image. |
| Build image | `docker build --build-arg VERSION=1.0.<N> -t user-api:1.0.<N> app`, `minikube image load ... --overwrite` | Every build gets an immutable tag `1.0.<BUILD_NUMBER>`. |
| Deploy | `scripts/deploy.sh api` with `APP_IMAGE=user-api:1.0.<N>` | Runs only on `main`. `DB_PASSWORD` comes from the Jenkins credential `db-password` via `withCredentials` and is passed to Helm as `--set image.tag` + `config.database.password`. Waits for the rollout, old pods to terminate and NodePort endpoints to converge before the smoke stage. |
| Smoke test | `scripts/smoke-test.sh` | Runs only on `main`; verifies CRUD, Nacos config/discovery, Prometheus and Grafana. |

`scripts/deploy.sh` now derives `image.repository` / `image.tag` from `APP_IMAGE`, so the default
`make deploy` behavior (`user-api:1.0.0`) is unchanged while CI deployments roll out their own tag.

Options: 30-minute pipeline timeout, no concurrent builds, last 10 builds kept, timestamps,
old image prune in `post`.

## Jenkins setup (already applied on this host)

Jenkins runs at `http://localhost:8081` and is started from
`/home/thomas/projects/servers/jenkins/docker-compose.yml`. The stock `jenkins/jenkins:lts`
container cannot run this pipeline because it has no Go/Docker/kubectl/Helm/minikube, no access to
the Docker socket, and its bridge network cannot reach minikube NodePorts. The compose file
therefore uses the custom image from [`ci/jenkins/Dockerfile`](../ci/jenkins/Dockerfile):

```yaml
services:
  jenkins:
    build:
      context: ../../golang/go-nacos/ci/jenkins
    image: go-nacos-jenkins:local
    container_name: jenkins
    restart: unless-stopped
    network_mode: host                 # reaches minikube NodePorts (192.168.49.x) + host services
    environment:
      JENKINS_OPTS: "--httpPort=8081"
      MINIKUBE_HOME: /home/thomas/.minikube
      KUBECONFIG: /home/thomas/.kube/config
      DOCKER_HOST: unix:///var/run/docker.sock
    env_file:
      - ../../golang/go-nacos/.env    # gitignored; DB_PASSWORD for the bootstrap hook only
    group_add:
      - "980"                         # host docker group GID (getent group docker)
    volumes:
      - ./data:/var/jenkins_home
      - /var/run/docker.sock:/var/run/docker.sock
      - /home/thomas/.minikube:/home/thomas/.minikube
      - /home/thomas/.kube:/home/thomas/.kube:ro
      - ../../golang/go-nacos/ci/jenkins/init.groovy.d:/var/jenkins_home/init.groovy.d:ro
      - ../../golang/go-nacos/ci/jenkins/job-config.xml:/opt/ci/jenkins/job-config.xml:ro
```

The image (`ci/jenkins/Dockerfile`) adds Go 1.26, Docker CLI + buildx, kubectl v1.37, Helm v4.1
and minikube v1.39 on top of `jenkins/jenkins:lts`. `network_mode: host` is what allows the
pipeline to reach `http://$(minikube ip):30080` (and Nacos/Prometheus/Grafana) from inside the
container; the Docker socket lets the build/load steps use the host daemon.

### Bootstrap automation

[`ci/jenkins/init.groovy.d/01-bootstrap.groovy`](../ci/jenkins/init.groovy.d/01-bootstrap.groovy)
runs on Jenkins startup and is idempotent:

1. Creates the global Secret Text credential **`db-password`** from the `DB_PASSWORD` environment
   variable injected by the gitignored `.env` (stored encrypted by Jenkins).
2. Creates the Pipeline-from-SCM job **`go-nacos-cicd`** from
   [`ci/jenkins/job-config.xml`](../ci/jenkins/job-config.xml) if it does not exist. The job tracks
   `https://github.com/thomashuan88/go-nacos.git`, branch `*/main`, `Jenkinsfile`.

To re-apply the setup on this host:

```bash
cd /home/thomas/projects/servers/jenkins
docker compose up -d --build     # rebuilds go-nacos-jenkins:local and recreates Jenkins
```

If the host Docker GID is not `980`, update `group_add` to `getent group docker | cut -d: -f3`.
If the host paths for `.minikube` / `.kube` differ, update the compose mounts accordingly.

## Running the pipeline

- **UI:** open `http://localhost:8081`, job **go-nacos-cicd**, click **Build Now**.
- **Trigger from code:** push to `main` (scheduled/polling is not configured by default).
- **CLI / API:** authenticate with your Jenkins user and `POST /job/go-nacos-cicd/build`.

Prerequisites (`make deploy` once) must already be satisfied in the target environment: PostgreSQL
container with `userdb`, Nacos and monitoring releases, and minikube running. The pipeline deploys
the application release (`charts/user-api`) and its Nacos config hook.

Typical successful console tail:

```
[Pipeline] stage (Test) ...
go version go1.26.0 linux/amd64
ok   user-api/internal/config ...
[Pipeline] stage (Build image) ...
Built ["user-api:1.0.1"]
[Pipeline] stage (Deploy) ...
Deploying user-api user-api:1.0.1 ...
deployment "user-api" successfully rolled out
[Pipeline] stage (Smoke test) ...
All smoke tests passed.
Finished: SUCCESS
```

## Secrets handling

- Real passwords never live in git: `.env` is gitignored and `.env.example` keeps `change-me`.
- Jenkins stores `DB_PASSWORD` as the encrypted credential `db-password`; the pipeline binds it with
  `withCredentials([string(...)])`, so Jenkins masks it in logs and it only reaches
  `scripts/deploy.sh` as an environment variable.
- `init.groovy.d` only creates the credential on first start; delete
  `com.cloudbees.plugins.credentials.SystemCredentialsProvider` entry from
  `/home/thomas/projects/servers/jenkins/data/credentials.xml` (or update it in the Jenkins UI) if
  the PostgreSQL password is rotated.

## Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `curl: (28) Connection timed out` to `192.168.49.2:30080` | Jenkins is not on host networking or not attached to the minikube network; use `network_mode: host`. |
| `permission denied while trying to connect to the Docker daemon socket` | `group_add` GID does not match the host `docker` group; update it and recreate the container. |
| `minikube profile list` shows no profile / wrong IP | `MINIKUBE_HOME` or the `/home/thomas/.minikube` mount is wrong. |
| `credential db-password not found` | `DB_PASSWORD` was missing from `.env` when Jenkins first starts; fix `.env`, remove `db-password` from Jenkins credentials (or the entry in `credentials.xml`) and restart Jenkins. |
| Job missing after restart | Check `ci/jenkins/job-config.xml` mount and `docker logs jenkins` for `[ci-bootstrap]` messages. |
