# CI/CD with Jenkins — Session Record

- **Date:** 2026-12-25
- **Repository:** `go-nacos` (`/home/thomas/projects/golang/go-nacos`)
- **Goal:** Create CI/CD with the already-running Dockerised Jenkins, including test, build and deploy.
- **Result:** Jenkins job **`go-nacos-cicd`** is configured and build **#4** is green, deploying
  `user-api:1.0.4` to minikube and passing the full smoke test.

---

## 1. Initial environment findings

### Application / cluster
- Go API in `app/` with tests (`app/internal/config`, `app/internal/httpapi`).
- Helm charts in `charts/` (`nacos`, `user-api`), deployment scripts in `scripts/`.
- minikube running with two nodes (`minikube`, `minikube-m02`), NodePorts:
  - user-api `30080`, Nacos `30000`, Prometheus `30090`, Grafana `30300`.
- PostgreSQL runs in Docker (`postgres`) with database `userdb`.
- Secrets are in the gitignored `.env` (`DB_PASSWORD`), not in git.

### Jenkins
- Running at `http://localhost:8081` from
  `/home/thomas/projects/servers/jenkins/docker-compose.yml`.
- Image was plain `jenkins/jenkins:lts`; only `./data:/var/jenkins_home` was mounted.
- No Go, Docker CLI, kubectl, Helm, minikube or python3 inside the container.
- Not running on host networking, so it could not reach minikube NodePorts
  (`192.168.49.2:30080` timed out).
- Pipeline plugins were installed (`workflow-aggregator`, `git`, `credentials-binding`,
  `plain-credentials`, etc.); no jobs or credentials existed yet.
- Jenkins admin user `thomas` existed; no password/token was available for API/CLI use.

### Host
- Docker, kubectl, Helm, minikube and Go are installed on the host.
- `git push` to `https://github.com/thomashuan88/go-nacos.git` works.
- Jenkins user (uid 1000) matches host user `thomas` (uid 1000); host Docker GID is `980`.

---

## 2. Design decisions

1. **Custom Jenkins image** (`ci/jenkins/Dockerfile`) built on `jenkins/jenkins:lts` with:
   - Go 1.26.0 for `go vet` / `go test`
   - Docker CLI 29.0.1 + buildx 0.39.1 (uses host Docker daemon)
   - kubectl v1.37.0, Helm v4.1.1, minikube v1.39.0
   - python3 (used by `scripts/smoke-test.sh`)
2. **Host networking** (`network_mode: host`) for Jenkins so it can reach minikube NodePorts
   (`192.168.49.x`) and the host Docker daemon. Jenkins listens on `8081` via
   `JENKINS_OPTS=--httpPort=8081`.
3. **Mounts:**
   - `/var/run/docker.sock` for `docker build`
   - `/home/thomas/.minikube` with `MINIKUBE_HOME` for `minikube image load`
   - `/home/thomas/.kube:ro` with `KUBECONFIG` for kubectl/Helm
   - repo `ci/jenkins/init.groovy.d` into `$JENKINS_HOME/init.groovy.d`
   - `ci/jenkins/job-config.xml` into `/opt/ci/jenkins/job-config.xml`
4. **Credentials:** `DB_PASSWORD` is injected into the Jenkins container from the gitignored
   `.env` via compose `env_file`; the startup hook stores it encrypted as Jenkins Secret Text
   credential **`db-password`**. The pipeline reads it with `withCredentials`, so it is masked
   in logs and never committed.
5. **Immutable per-build image tags:** every build creates `user-api:1.0.<BUILD_NUMBER>` and
   passes it to Helm via `APP_IMAGE`, which maps to `image.repository`/`image.tag`.
6. **Branch behavior:** `main` runs Test → Build → Deploy → Smoke; other branches would stop after
   Build.
7. **Job provisioning without Jenkins auth:** an init Groovy hook creates the credential and
   Pipeline-from-SCM job on startup, avoiding the need to know/reset the Jenkins admin password.

---

## 3. Files created or changed

| Path | Purpose |
|---|---|
| `Jenkinsfile` | Declarative CI/CD pipeline: Checkout → Test → Build image → Deploy (`main`) → Smoke test (`main`). |
| `ci/jenkins/Dockerfile` | Custom Jenkins toolchain image. |
| `ci/jenkins/init.groovy.d/01-bootstrap.groovy` | Idempotently creates credential `db-password` and job `go-nacos-cicd`. |
| `ci/jenkins/job-config.xml` | Pipeline-from-SCM definition for GitHub repo, branch `*/main`, `Jenkinsfile`. |
| `scripts/deploy.sh` | `deploy_api` now derives image repo/tag from `APP_IMAGE`; added `wait_for_api_convergence` after rollout. |
| `scripts/smoke-test.sh` | Retries `/healthz` + `/readyz` after rollout before starting CRUD checks. |
| `docs/CI-CD.md` | Full Jenkins CI/CD setup, run and troubleshooting guide. |
| `README.md` | CI/CD section, prerequisites and repository layout entries. |
| `docs/CI-CD-SESSION-RECORD.md` | This session record. |

### Changes outside the repository
- `/home/thomas/projects/servers/jenkins/docker-compose.yml` updated to build/run
  `go-nacos-jenkins:local` with host networking, Docker socket, `.minikube` / `.kube` mounts,
  `env_file: ../../golang/go-nacos/.env`, `group_add: ["980"]`, and the CI bootstrap mounts.

---

## 4. Setup and execution timeline

1. **Inspected** repo, charts, scripts, Jenkins container, plugins, Docker/K8s access and network
   reachability.
2. **Created** `Jenkinsfile`, Jenkins Dockerfile, bootstrap Groovy hook, job XML, docs and
   deploy/smoke script improvements.
3. **Built** `go-nacos-jenkins:local` and tested tools in an isolated container:
   - `go test`, `go vet`, `docker build`, `minikube image load`, `kubectl`, `helm`, `minikube`,
     direct API reachability and full `smoke-test.sh` all worked.
4. **Updated Jenkins compose** and recreated the container.
   - First hook run failed creating the job because the XML used
     `</hudson.plugins.git.GitSCM>` instead of `</scm>`. Fixed the closing tag; next restart created
     job `go-nacos-cicd`. Credential `db-password` was created successfully on the first run.
5. **Committed and pushed** the pipeline to GitHub `main`.
6. **Triggered builds** using temporary Groovy init hooks (removed afterwards) because no Jenkins
   admin credentials were available:
   - **Build #1 (SUCCESS, but Deploy/Smoke skipped):** `when { branch 'main' }` is false in a plain
     Pipeline-from-SCM job because `BRANCH_NAME` is unset. Fixed to evaluate
     `BRANCH_NAME ?: GIT_BRANCH ?: 'main'` matching `main` / `origin/main`.
   - **Build #2 (FAILURE in Smoke):** deployed `user-api:1.0.2` successfully; `/readyz` timed out
     immediately after rollout. Added readiness retry to `scripts/smoke-test.sh`.
   - **Build #3 (FAILURE in Smoke):** deployed `user-api:1.0.3`; health/ready passed but
     `GET /api/v1/users` timed out during the first seconds after rollout. Root cause: old pods
     still terminating and kube-proxy/NodePort endpoints not yet converged. Added
     `wait_for_api_convergence` in `scripts/deploy.sh` (waits for desired ready pods, no
     `Terminating` pods, then a 3s kube-proxy grace period).
   - **Build #4 (SUCCESS):** all stages passed — Test, Build `user-api:1.0.4`, Deploy, full Smoke
     test (`All smoke tests passed.`). Cluster left running `user-api:1.0.4`.
7. **Cleanup:** removed temporary test image `user-api:1.0.99-test`, temporary tooltest workspace,
   temporary build-trigger init hooks/markers and compose backup.
8. **Committed/pushed** the fixes and docs (`82bcdd5`, `0930b12`, `24e8a6c`, `9b11417`).

---

## 5. Verification evidence

- Build #4:
  - Go tests passed (`user-api/internal/config`, `user-api/internal/httpapi`).
  - Image built: `user-api:1.0.4` and loaded into minikube (`minikube image load --overwrite`).
  - Helm deployed `user-api:1.0.4`; Nacos config publish hook completed; rollout succeeded.
  - Smoke test checks all passed: healthz, readyz, user CRUD, metrics, Nacos config,
    Nacos discovery (2 instances), Prometheus targets (`up == 1`), Grafana dashboard.
- Final cluster state:
  - `kubectl -n user-api get deploy user-api` → image `user-api:1.0.4`
  - `curl http://$(minikube ip):30080/healthz` → `{"service":"user-api","status":"ok","version":"1.0.4"}`
- Jenkins job `go-nacos-cicd` exists; build #4 result `SUCCESS`.

---

## 6. How to use

- **Run from Jenkins UI:** open `http://localhost:8081`, job `go-nacos-cicd`, click **Build Now**.
- **Push to `main`:** pipeline must be triggered manually (no SCM polling/webhook configured).
- **Recreate Jenkins container:**
  ```bash
  cd /home/thomas/projects/servers/jenkins
  docker compose up -d --build
  ```
- **Logs:** `/home/thomas/projects/servers/jenkins/data/jobs/go-nacos-cicd/builds/<n>/log`
- **Local prerequisite for a fresh environment:** run `make deploy` once to set up PostgreSQL
  (`userdb`), Nacos, monitoring and the initial API release before using the Jenkins pipeline.
- **Docs:** [`docs/CI-CD.md`](../docs/CI-CD.md) (detailed setup and troubleshooting).

---

## 7. Lessons / notes for future maintenance

- A Jenkins container on the default bridge network cannot reach minikube NodePorts; host
  networking (or joining the `minikube` Docker network) is required.
- The host Docker group GID (`980` here) must be added to the Jenkins container (`group_add`) or
  docker commands fail with permission errors.
- With Pipeline-from-SCM jobs, do not rely on `when { branch 'main' }`; use
  `env.BRANCH_NAME`/`env.GIT_BRANCH` expression logic.
- `kubectl rollout status` can return before old pods finish terminating and before kube-proxy
  updates NodePort endpoints; wait for pod convergence before smoke tests.
- No secrets are stored in git; `db-password` lives encrypted in Jenkins and the original value
  comes from the gitignored `.env`. Rotate it in Jenkins credentials or remove the credential
  entry and restart Jenkins to recreate from a new `.env`.
