# Continuous deployment to a single K3s host

`podless-update` is a small pull-based deployer. A systemd timer runs it every 2 minutes on the
server. When `main` has a new commit and [CI](../../../.github/workflows/ci.yml) passed on it, it
builds the gateway image from that commit, rolls it out, checks that everything still answers, and
rolls back if anything fails.

Nothing is pushed to the server from outside: GitHub holds no SSH key or other secret, no
self-hosted runner runs code from pull requests, and no port is opened. The server only reads public
data from GitHub (`git ls-remote`, `git fetch` and the public checks API).

```text
push to main ──▶ GitHub Actions CI (vet, race tests, image build, shellcheck)
                         │ passed
every 2 min:  podless-update ── git fetch ── docker build ── k3s ctr import ── kubectl apply -k
                         │                                                         │
                         └──────────── rollback to last good ◀── health check failed
```

## What one run does

1. Reads the newest commit on `main` with `git ls-remote`. Stops if it is the commit already
   handled, or one marked bad.
2. Fetches it and refuses to go on if `main` was rewritten (the new commit does not descend from the
   local clone). A force-push never gets deployed.
3. If only `manual/` or Markdown files changed since the last deploy, moves the clone forward and
   stops. Nothing restarts.
4. Waits until every job in `REQUIRED_CHECKS` finished with success on that commit. It only trusts
   check runs made by GitHub Actions. A failed job marks the commit bad.
5. Builds `dev.local/gateway:git-<12 hex sha>` from a `git archive` of the commit and imports it into
   K3s.
6. Applies `rbac.yaml` and `gateway.yaml` from that commit through a kustomize overlay. The overlay
   sets the image tag, `GATEWAY_NAMESPACES`, `GATEWAY_IDLE_TIMEOUT` and any `EXTRA_PATCH` in one
   change, so the gateway restarts once.
7. Checks that the rollout finished, `/readyz` answers 200, `/status` lists every app in
   `EXPECTED_APPS` and every URL in `PUBLIC_URLS` answers below 500.
8. On success, records the commit as the last good one and keeps only the newest `KEEP_IMAGES`
   gateway images. On failure, marks the commit bad and applies the last good commit and image
   again. With no last good commit yet (the first deploy), it runs `kubectl rollout undo`.

Each deploy restarts the gateway (one replica, `strategy: Recreate`), so apps behind it are
unreachable for a few seconds.

## Install on the server

As root, on a host that already runs K3s and Docker, as `deploy.sh` expects:

```sh
apt-get install -y git jq curl
git clone https://github.com/LuisHBarros/go-podless /opt/go-podless

cd /opt/go-podless/gateway/deploy/updater
install -m 0755 podless-update.sh /usr/local/sbin/podless-update
install -m 0600 podless-update.env.example /etc/podless-update.env
install -m 0644 podless-update.service podless-update.timer /etc/systemd/system/
```

Edit `/etc/podless-update.env`. Each setting is explained in
[`podless-update.env.example`](podless-update.env.example). At least set:

- `GATEWAY_NAMESPACES` and `GATEWAY_IDLE_TIMEOUT` to what the server runs today;
- `EXPECTED_APPS` to the apps `/status` must list;
- `PUBLIC_URLS` to a page or two behind the proxy, or leave it empty.

Roles and RoleBindings for extra namespaces are not part of `rbac.yaml`, so the updater never touches
them. Keep creating them as you do now.

Then run the first deploy by hand and watch it:

```sh
systemctl daemon-reload
systemctl start podless-update.service     # deploys the current main, if CI passed on it
journalctl -u podless-update -n 50
systemctl enable --now podless-update.timer
```

## Day to day

| Task | Command |
|---|---|
| Follow the log | `journalctl -u podless-update -f` |
| See the next run | `systemctl list-timers podless-update.timer` |
| Pause deploys | `systemctl stop podless-update.timer` (and `start` to resume) |
| Deployed commit | `cat /var/lib/podless-update/last-good` |
| Retry a commit marked bad | delete its line from `/var/lib/podless-update/bad-shas` |

The script in `/usr/local/sbin` is a copy on purpose: a change to the updater in the repository is
not run as root until you install it again with the `install -m 0755` line above.

`gateway/deploy/deploy.sh` still works for a manual deploy. It applies `gateway.yaml` without the
overlay, so it brings back the manifest's namespaces and idle timeout until the next deploy by the
updater.

## Protect `main`

Whoever can push to `main` can run code as root on the server, because the updater builds and
deploys whatever lands there once CI passes. In the repository's **Settings → Branches**, add a
rule for `main` that:

- requires a pull request before merging;
- requires the status checks `Go vet and tests`, `Gateway image build` and
  `Deploy scripts lint` to pass;
- blocks force pushes and deletion.

The updater also refuses a rewritten `main` on its own, but the branch rule stops it at GitHub.
