# Secret Masking & Git History Scrub — Record

This document records what was done to remove the PostgreSQL password from tracked files and
from the git history of this repository, how the secret is handled now, how to verify it, and
what still needs attention (rotation + GitHub cache).

> The real password is **not** written in this file. It lives only in the gitignored `.env`
> on the machine that deploys the stack (and in the cluster's runtime Secret/Nacos config).

---

## 1. What happened

- The database password had been written directly into several tracked files:
  - `charts/user-api/values.yaml`
  - `deploy/values/user-api.yaml`
  - `deploy/nacos-config/user-api.yaml`
  - `README.md`
  - `docs/IMPLEMENTATION-GUIDE.md`
- It had also been committed and pushed to the **public** GitHub repository
  `thomashuan88/go-nacos` in old commits `55c8971` (first commit), `5798785` (implementation) and
  `eb7350c` (check resources).
- Goal: tracked files and git history must contain only placeholders; the real value is supplied
  locally at deploy time and never committed.

---

## 2. How the secret flows now

```
.env  (gitignored, chmod 600, holds DB_PASSWORD)
  │
  ▼
scripts/deploy.sh  (loads .env, fails if DB_PASSWORD missing/placeholder)
  │  helm upgrade --install user-api ... \
  │    -f deploy/values/user-api.yaml \
  │    --set-string config.database.password="$DB_PASSWORD"
  ▼
Helm release values (runtime, in-cluster secret sh.helm.release.v1.user-api.vN)
  │
  ▼
Kubernetes Secret user-api-db  (pre-install/pre-upgrade hook, weight -10)
  │
  ▼
Hook Job user-api-nacos-config (weight -5): sed __DB_PASSWORD__ → real value
  │  POST /nacos/v1/cs/configs
  ▼
Nacos config DEFAULT_GROUP/user-api.yaml  →  Go API reads it at startup
```

Tracked files contain only:

| File | Placeholder |
|---|---|
| `charts/user-api/values.yaml` | `password: "change-me"` |
| `deploy/values/user-api.yaml` | `password: "change-me"` |
| `deploy/nacos-config/user-api.yaml` | `password: "__DB_PASSWORD__"` |
| `README.md`, `docs/*.md` | `<DB_PASSWORD>` / `$DB_PASSWORD` / descriptive text |

---

## 3. Files changed / added

| File | Status | Purpose |
|---|---|---|
| `.env` | new, **untracked**, mode 600 | real `DB_PASSWORD` for local deploys; ignored by git |
| `.env.example` | new, tracked | template (`DB_PASSWORD=change-me`) + instructions |
| `.gitignore` | modified | ignores `.env`, `.env.*` (except `.env.example`), `deploy/values/*.local.yaml` |
| `charts/user-api/values.yaml` | modified | placeholder `change-me` + comment |
| `deploy/values/user-api.yaml` | modified | placeholder `change-me` + comment |
| `deploy/nacos-config/user-api.yaml` | modified | placeholder `__DB_PASSWORD__` |
| `scripts/deploy.sh` | modified | loads `.env`, `require_db_password`, passes `--set-string config.database.password="$DB_PASSWORD"` |
| `scripts/toggle-readonly.sh` | new | toggles `features.read_only` in Nacos while preserving the rest of the config (no password needed) |
| `README.md` | modified | `.env` workflow, masked password references, toggle script usage |
| `docs/IMPLEMENTATION-GUIDE.md` | modified | same, plus secrets-handling notes |
| `docs/RESOURCE-CAPACITY-CHECK.md` | unchanged | contains no credentials |

---

## 4. What was verified after masking

```bash
# 1. No password in tracked files / working tree
git grep -n '<old-password>' || echo "clean"          # -> clean
grep -rn '<old-password>' --exclude-dir=.git --exclude=.env . || echo "clean"

# 2. .env is ignored and not tracked
git check-ignore -v .env                               # -> .gitignore:11:.env  .env
git ls-files | grep -x '.env' || echo "not tracked"    # -> not tracked
ls -l .env                                             # -> -rw------- (mode 600)

# 3. Deploy path still works with the env-injected password
./scripts/deploy.sh api                                # hook Job republishes config to Nacos
curl -s "http://$(minikube ip):30000/nacos/v1/cs/configs?dataId=user-api.yaml&group=DEFAULT_GROUP" \
  | grep -q 'password: "<real value>"' && echo "runtime config OK"

# 4. Read-only toggle works without exposing the password
./scripts/toggle-readonly.sh true
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://$(minikube ip):30080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"roletest","email":"roletest@example.com","full_name":"Role Test"}'  # -> 503
./scripts/toggle-readonly.sh false

# 5. Full smoke test
./scripts/smoke-test.sh                                 # -> All smoke tests passed.
```

Result at the time of this record: all checks passed; Nacos runtime config had the real
password injected; tracked files and history are clean.

---

## 5. Git history scrub (what was executed)

The password was already in 3 pushed commits on `main` (`55c8971` first commit, `5798785`
implementation, `eb7350c` check resources) in a public repo. Steps taken:

```bash
# a) commit the masked working tree (new commit on top; .env is NOT included)
git add .gitignore .env.example README.md charts/user-api/values.yaml \
        deploy/nacos-config/user-api.yaml deploy/values/user-api.yaml \
        docs/IMPLEMENTATION-GUIDE.md scripts/deploy.sh scripts/toggle-readonly.sh
git commit -m "mask db password: use gitignored .env and placeholders"
# -> b8b3e23 (pre-rewrite hash)

# b) rewrite every commit, replacing the old password with "change-me"
cat > /tmp/scrub-password.sh <<'SCRIPT'
#!/bin/sh
grep -rlI '<old-password>' . 2>/dev/null | while IFS= read -r f; do
  sed -i 's/<old-password>/change-me/g' "$f"
done
exit 0
SCRIPT
chmod +x /tmp/scrub-password.sh
FILTER_BRANCH_SQUELCH_WARNING=1 git filter-branch --force \
  --tree-filter /tmp/scrub-password.sh -- --all

# c) drop filter-branch backup refs and purge old objects
git for-each-ref --format='%(refname)' refs/original/ | xargs -r -n1 git update-ref -d
git reflog expire --expire=now --all
git gc --prune=now --quiet

# d) force-push the rewritten history (remote still had old tip eb7350c)
GIT_TERMINAL_PROMPT=0 git push \
  --force-with-lease=refs/heads/main:eb7350c007a5202932e37672544100708791e8fb \
  origin main
```

Resulting history (new hashes):

| New commit | Message |
|---|---|
| `ad46d82` | mask db password: use gitignored .env and placeholders |
| `86df867` | check resources |
| `6395d29` | implementation |
| `b58728e` | first commit |

Remote `refs/heads/main` was updated to `ad46d82` (verified with `git ls-remote origin`).
Old objects were purged locally (`git gc --prune=now`), and `git log --all -S '<old-password>'`
plus a per-commit `git grep` returned nothing.

---

## 6. Post-incident actions still recommended

1. **Rotate the PostgreSQL password** — it was publicly visible on GitHub for a period, and
   GitHub may still serve the old commit by direct SHA (`eb7350c...`) from its cache even though
   `main` no longer points to it. Treat it as compromised.

   Warning: the `postgres` user is shared with other databases in the same Docker container
   (`gold_trading`, `market_data`, `maybank-data`), so rotating it affects those too.

   ```bash
   # 1. change it in PostgreSQL
   docker exec -it postgres psql -U postgres -c "ALTER USER postgres PASSWORD 'new-strong-password';"

   # 2. update the untracked .env on this machine (never commit it)
   sed -i 's/^DB_PASSWORD=.*/DB_PASSWORD=new-strong-password/' .env

   # 3. republish the Nacos config with the new password and verify
   make deploy-api
   make smoke
   ```
2. **Purge GitHub's cached old commit** — either make the repository private (Settings →
   General → Danger Zone → Change visibility) or open a GitHub Support request to remove the
   cached commit object, or simply rely on rotation (the leaked password becomes useless).
3. **Don't re-clone/keep the old history anywhere else** — any other clone containing `eb7350c`
   still has the old password in its objects; rotate makes that harmless.

---

## 7. How to avoid this in the future

- Never put real credentials in charts, values files, README, or docs. Use placeholders
  (`change-me`, `__DB_PASSWORD__`) and inject from `.env` / a secret manager.
- Before committing/deploying, run a quick check:
  ```bash
  git grep -nE '<old-password>|<other-secret>' || echo "no secrets"
  git diff --cached | grep -nE 'password|secret|token' || true
  git status --short --ignored | grep -E '\.env$'   # confirm .env is ignored, not staged
  ```
- Optional pre-commit hook (`.git/hooks/pre-commit`) to block known secrets:
  ```bash
  #!/bin/sh
  # Store the patterns outside the repo so the hook itself contains no secrets, e.g.:
  #   mkdir -p ~/.config && printf 'DB_PASSWORD=[^c]\n<old-password>\n' > ~/.config/go-nacos-secret-patterns
  PATTERNS="${HOME}/.config/go-nacos-secret-patterns"
  if [ -f "$PATTERNS" ] && git diff --cached | grep -qiE -f "$PATTERNS"; then
    echo "Refusing to commit: possible credential detected" >&2
    exit 1
  fi
  ```
  (Keep the hook local — `.git/hooks/` is not tracked — and never put the real password
  pattern inside a tracked file.)
- `scripts/deploy.sh` already fails fast if `DB_PASSWORD` is unset or still `change-me`:
  ```bash
  require_db_password() {
    if [ -z "${DB_PASSWORD:-}" ] || [ "$DB_PASSWORD" = "change-me" ]; then
      echo "ERROR: DB_PASSWORD is not set. Copy .env.example to .env and set DB_PASSWORD (it is gitignored)." >&2
      exit 1
    fi
  }
  ```
- New machine setup:
  ```bash
  cp .env.example .env     # set DB_PASSWORD=<real value>
  chmod 600 .env
  make deploy
  ```
