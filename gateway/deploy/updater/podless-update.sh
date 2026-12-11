#!/usr/bin/env bash
# Pull-based deploy for a single K3s host. Run by podless-update.timer every 2 minutes, as root.
#
# Each run:
#   1. asks GitHub for the newest commit on $BRANCH (git ls-remote, no token);
#   2. does nothing if it is the commit already handled, or one marked bad;
#   3. refuses a branch that was rewritten (the new commit must descend from the local clone);
#   4. if only manual/ or Markdown changed since the last deploy, moves the clone forward and stops;
#   5. otherwise waits until the CI jobs in REQUIRED_CHECKS passed on that commit (public GitHub API);
#   6. builds dev.local/gateway:git-<sha> from that commit, imports it into K3s, and applies
#      rbac.yaml + gateway.yaml through a kustomize overlay that sets the image tag and the
#      server's own settings (namespaces, idle timeout) in a single rollout;
#   7. checks the rollout, /readyz, /status and the public URLs, and on any failure rolls back to the
#      last good commit and marks the new one bad so it is not tried again.
#
# Settings come from the environment (EnvironmentFile=/etc/podless-update.env in the service).
# See podless-update.env.example. Logs go to stdout, which systemd sends to the journal:
#   journalctl -u podless-update -f
set -euo pipefail
umask 077

# ---- settings -------------------------------------------------------------------------------
REPO_DIR="${REPO_DIR:-/opt/go-podless}"
BRANCH="${BRANCH:-main}"
GITHUB_REPO="${GITHUB_REPO:-LuisHBarros/go-podless}"
REQUIRED_CHECKS="${REQUIRED_CHECKS:-Go vet and tests,Gateway image build,Deploy scripts lint}"
STATE_DIR="${STATE_DIR:-/var/lib/podless-update}"
KUBECTL="${KUBECTL:-kubectl}"
NAMESPACE="${NAMESPACE:-default}"
GATEWAY_NAMESPACES="${GATEWAY_NAMESPACES:-default}"
GATEWAY_IDLE_TIMEOUT="${GATEWAY_IDLE_TIMEOUT:-10m}"
EXTRA_PATCH="${EXTRA_PATCH:-}"
ADMIN_URL="${ADMIN_URL:-http://127.0.0.1:30081}"
EXPECTED_APPS="${EXPECTED_APPS:-}"
PUBLIC_URLS="${PUBLIC_URLS:-}"
ROLLOUT_TIMEOUT="${ROLLOUT_TIMEOUT:-180s}"
HEALTH_TIMEOUT="${HEALTH_TIMEOUT:-120}"
KEEP_IMAGES="${KEEP_IMAGES:-3}"
SKIP_PATHS="${SKIP_PATHS:-^(manual/.*|.*\.md)$}"

IMAGE_REPO="dev.local/gateway"
TAG_PREFIX="git-"

# ---- helpers --------------------------------------------------------------------------------
log() { printf '%s\n' "$*"; }
warn() { printf 'WARNING: %s\n' "$*"; }
die() { printf 'ERROR: %s\n' "$*"; exit 1; }

read -r -a KUBECTL_CMD <<<"${KUBECTL}"
k() { "${KUBECTL_CMD[@]}" -n "${NAMESPACE}" "$@"; }
g() { git -C "${REPO_DIR}" "$@"; }

tag_for() {
  local sha="$1"
  printf '%s%s' "${TAG_PREFIX}" "${sha:0:12}"
}

is_bad() {
  local sha="$1"
  [[ -f "${STATE_DIR}/bad-shas" ]] && grep -qxF "${sha}" "${STATE_DIR}/bad-shas"
}

mark_bad() {
  local sha="$1" reason="$2"
  printf '%s\n' "${sha}" >>"${STATE_DIR}/bad-shas"
  log "Marked ${sha} as bad: ${reason}. It will not be retried; push a new commit, or delete its line from ${STATE_DIR}/bad-shas to retry it."
}

validate_settings() {
  [[ "${GATEWAY_NAMESPACES}" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?(,[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$ ]] ||
    die "GATEWAY_NAMESPACES='${GATEWAY_NAMESPACES}': use namespace names separated by commas"
  [[ "${GATEWAY_IDLE_TIMEOUT}" =~ ^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$ ]] ||
    die "GATEWAY_IDLE_TIMEOUT='${GATEWAY_IDLE_TIMEOUT}': use a Go duration such as 30m"
  [[ "${NAMESPACE}" =~ ^[a-z0-9]([-a-z0-9]*[a-z0-9])?$ ]] || die "NAMESPACE='${NAMESPACE}' is not a namespace name"
  [[ "${HEALTH_TIMEOUT}" =~ ^[0-9]+$ ]] || die "HEALTH_TIMEOUT must be a number of seconds"
  [[ "${KEEP_IMAGES}" =~ ^[1-9][0-9]*$ ]] || die "KEEP_IMAGES must be 1 or more"
  [[ "${GITHUB_REPO}" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "GITHUB_REPO must look like owner/name"
  [[ -z "${EXTRA_PATCH}" || -r "${EXTRA_PATCH}" ]] || die "EXTRA_PATCH=${EXTRA_PATCH} is not a readable file"
  for app in ${EXPECTED_APPS}; do
    [[ "${app}" == */* ]] || die "EXPECTED_APPS entry '${app}' must be namespace/name"
  done
}

# ---- CI status ------------------------------------------------------------------------------
# Prints success, pending or failure for a commit, looking only at check runs made by GitHub Actions.
ci_state() {
  local sha="$1" json name run status conclusion result=success
  if ! json="$(curl -fsSL --proto '=https' --proto-redir '=https' --max-time 20 \
      -H 'Accept: application/vnd.github+json' -H 'X-GitHub-Api-Version: 2022-11-28' \
      "https://api.github.com/repos/${GITHUB_REPO}/commits/${sha}/check-runs?per_page=100")"; then
    warn "could not read CI results for ${sha} from the GitHub API; will try again next run" >&2
    printf 'pending'
    return
  fi
  local IFS=','
  for name in ${REQUIRED_CHECKS}; do
    name="${name#"${name%%[![:space:]]*}"}"; name="${name%"${name##*[![:space:]]}"}"
    [[ -n "${name}" ]] || continue
    run="$(jq -c --arg n "${name}" \
      '[.check_runs[] | select(.name == $n and .app.slug == "github-actions")] | sort_by(.started_at) | last // empty' \
      <<<"${json}")"
    if [[ -z "${run}" ]]; then result=pending; continue; fi
    status="$(jq -r '.status' <<<"${run}")"
    conclusion="$(jq -r '.conclusion // ""' <<<"${run}")"
    if [[ "${status}" != completed || "${conclusion}" == cancelled ]]; then
      [[ "${result}" == failure ]] || result=pending
    elif [[ "${conclusion}" != success ]]; then
      printf 'CI job "%s" ended with %s\n' "${name}" "${conclusion}" >&2
      result=failure
    fi
  done
  printf '%s' "${result}"
}

# ---- deploy ---------------------------------------------------------------------------------
# Renders the manifests of commit $1 with image tag $2 into folder $3 and applies them.
apply_release() {
  local sha="$1" tag="$2" dir="$3"
  mkdir -p "${dir}"
  g show "${sha}:gateway/deploy/rbac.yaml" >"${dir}/rbac.yaml" || return 1
  g show "${sha}:gateway/deploy/gateway.yaml" >"${dir}/gateway.yaml" || return 1
  cat >"${dir}/release-patch.yaml" <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: gateway
  namespace: ${NAMESPACE}
  annotations:
    kubernetes.io/change-cause: "podless-update ${sha}"
spec:
  template:
    metadata:
      annotations:
        go-podless/commit: "${sha}"
    spec:
      containers:
        - name: gateway
          env:
            - name: GATEWAY_NAMESPACES
              value: "${GATEWAY_NAMESPACES}"
            - name: GATEWAY_IDLE_TIMEOUT
              value: "${GATEWAY_IDLE_TIMEOUT}"
EOF
  {
    printf 'apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n'
    printf 'resources:\n  - rbac.yaml\n  - gateway.yaml\n'
    printf 'images:\n  - name: %s\n    newTag: "%s"\n' "${IMAGE_REPO}" "${tag}"
    printf 'patches:\n  - path: release-patch.yaml\n'
    if [[ -n "${EXTRA_PATCH}" ]]; then
      cp "${EXTRA_PATCH}" "${dir}/extra-patch.yaml"
      printf '  - path: extra-patch.yaml\n'
    fi
  } >"${dir}/kustomization.yaml"
  "${KUBECTL_CMD[@]}" apply -k "${dir}"
}

LAST_HEALTH_ERROR=""
health_once() {
  local body app url code
  if ! curl -fsS --max-time 5 -o /dev/null "${ADMIN_URL}/readyz"; then
    LAST_HEALTH_ERROR="${ADMIN_URL}/readyz is not answering 200"; return 1
  fi
  if ! body="$(curl -fsS --max-time 10 "${ADMIN_URL}/status")"; then
    LAST_HEALTH_ERROR="${ADMIN_URL}/status is not answering"; return 1
  fi
  for app in ${EXPECTED_APPS}; do
    if ! jq -e --arg ns "${app%%/*}" --arg n "${app#*/}" \
        '.apps | any(.namespace == $ns and .name == $n)' >/dev/null <<<"${body}"; then
      LAST_HEALTH_ERROR="/status does not list ${app}"; return 1
    fi
  done
  for url in ${PUBLIC_URLS}; do
    # Long timeout: a request to a sleeping app waits while the gateway wakes it.
    code="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 70 "${url}" || true)"
    if [[ ! "${code}" =~ ^[234][0-9][0-9]$ ]]; then
      LAST_HEALTH_ERROR="${url} answered ${code:-nothing}"; return 1
    fi
  done
}

healthy() {
  local deadline=$((SECONDS + HEALTH_TIMEOUT))
  if ! k rollout status deploy/gateway --timeout="${ROLLOUT_TIMEOUT}"; then
    LAST_HEALTH_ERROR="the gateway rollout did not finish within ${ROLLOUT_TIMEOUT}"; return 1
  fi
  until health_once; do
    if ((SECONDS >= deadline)); then return 1; fi
    sleep 5
  done
}

image_present() {
  local tag="$1" refs
  refs="$(k3s ctr images ls -q)"
  grep -qxF "${IMAGE_REPO}:${tag}" <<<"${refs}"
}

rollback() {
  local good="" dir="$1"
  [[ -f "${STATE_DIR}/last-good" ]] && good="$(<"${STATE_DIR}/last-good")"
  if [[ -n "${good}" ]] && image_present "$(tag_for "${good}")"; then
    log "Rolling back to ${good} ($(tag_for "${good}"))"
    if ! apply_release "${good}" "$(tag_for "${good}")" "${dir}"; then
      warn "could not apply ${good} for the rollback. Check the gateway by hand."; return 1
    fi
  else
    log "No earlier image built by this updater is available; undoing the last rollout instead"
    if ! k rollout undo deploy/gateway; then
      warn "kubectl rollout undo failed. Check the gateway by hand."; return 1
    fi
  fi
  if healthy; then
    log "Rollback done; the gateway is healthy again"
  else
    warn "the gateway is still unhealthy after the rollback: ${LAST_HEALTH_ERROR}. Check it by hand."
  fi
}

# Keeps the newest KEEP_IMAGES deployed tags (and nothing else of ours) in K3s and Docker.
prune_images() {
  local keep ref refs
  keep="$(<"${STATE_DIR}/deployed-tags")"
  refs="$(k3s ctr images ls -q)"
  while read -r ref; do
    [[ "${ref}" == "${IMAGE_REPO}:${TAG_PREFIX}"* ]] || continue
    grep -qxF "${ref#*:}" <<<"${keep}" && continue
    if k3s ctr images rm "${ref}" >/dev/null; then log "Removed old image ${ref} from K3s"; else warn "could not remove ${ref} from K3s"; fi
  done <<<"${refs}"
  refs="$(docker image ls --format '{{.Repository}}:{{.Tag}}' "${IMAGE_REPO}")"
  while read -r ref; do
    [[ "${ref}" == "${IMAGE_REPO}:${TAG_PREFIX}"* ]] || continue
    grep -qxF "${ref#*:}" <<<"${keep}" && continue
    if docker image rm "${ref}" >/dev/null; then log "Removed old image ${ref} from Docker"; else warn "could not remove ${ref} from Docker"; fi
  done <<<"${refs}"
}

record_deployed() {
  local sha="$1" tag="$2" list=""
  printf '%s\n' "${sha}" >"${STATE_DIR}/last-good"
  [[ -f "${STATE_DIR}/deployed-tags" ]] && list="$(grep -vxF "${tag}" "${STATE_DIR}/deployed-tags" || true)"
  printf '%s\n%s\n' "${tag}" "${list}" | awk -v k="${KEEP_IMAGES}" 'NF && n < k { print; n++ }' >"${STATE_DIR}/deployed-tags.new"
  mv "${STATE_DIR}/deployed-tags.new" "${STATE_DIR}/deployed-tags"
}

# ---- main -----------------------------------------------------------------------------------
main() {
  local cmd
  for cmd in git docker jq curl k3s flock tar "${KUBECTL_CMD[0]}"; do
    command -v "${cmd}" >/dev/null || die "${cmd} is not installed"
  done
  validate_settings
  [[ -d "${REPO_DIR}/.git" ]] || die "${REPO_DIR} is not a git clone (see the install steps in the README)"

  mkdir -p "${STATE_DIR}"
  exec 9>"${STATE_DIR}/lock"
  flock -n 9 || { log "Another run is still going; skipping this one"; exit 0; }

  local remote local_sha last_good=""
  remote="$(g ls-remote --exit-code origin "refs/heads/${BRANCH}" | cut -f1)"
  [[ "${remote}" =~ ^[0-9a-f]{40}$ ]] || die "unexpected answer from git ls-remote: '${remote}'"
  local_sha="$(g rev-parse HEAD)"
  [[ -f "${STATE_DIR}/last-good" ]] && last_good="$(<"${STATE_DIR}/last-good")"

  # Nothing new. Without a last-good commit (first run), deploy what the clone points at.
  if [[ "${remote}" == "${local_sha}" && -n "${last_good}" ]]; then exit 0; fi
  if is_bad "${remote}"; then exit 0; fi

  g fetch --quiet --no-tags origin "+refs/heads/${BRANCH}:refs/remotes/origin/${BRANCH}"
  remote="$(g rev-parse "refs/remotes/origin/${BRANCH}")"
  if is_bad "${remote}"; then exit 0; fi

  if ! g merge-base --is-ancestor "${local_sha}" "${remote}"; then
    mark_bad "${remote}" "${BRANCH} was rewritten: it no longer contains ${local_sha}"
    die "refusing to deploy a rewritten ${BRANCH}; fix the history or re-clone ${REPO_DIR} by hand"
  fi

  if [[ -n "${last_good}" ]]; then
    local changed
    changed="$(g diff --name-only "${last_good}" "${remote}")"
    if [[ -z "$(grep -Ev "${SKIP_PATHS}" <<<"${changed}" || true)" ]]; then
      g merge --ff-only --quiet "${remote}"
      log "${remote} changes only docs (manual/ or Markdown); clone moved forward, nothing to deploy"
      exit 0
    fi
  fi

  local ci
  ci="$(ci_state "${remote}")"
  case "${ci}" in
    pending)
      if [[ "$(cat "${STATE_DIR}/waiting" 2>/dev/null || true)" != "${remote}" ]]; then
        printf '%s\n' "${remote}" >"${STATE_DIR}/waiting"
        log "New commit ${remote}: waiting for CI (${REQUIRED_CHECKS})"
      fi
      exit 0
      ;;
    failure)
      mark_bad "${remote}" "CI did not pass"
      exit 0
      ;;
    success) ;;
    *) die "unexpected CI state '${ci}'" ;;
  esac
  rm -f "${STATE_DIR}/waiting"

  local tag image work
  tag="$(tag_for "${remote}")"
  image="${IMAGE_REPO}:${tag}"
  work="$(mktemp -d)"
  # shellcheck disable=SC2064 # expand now: work is local to main
  trap "rm -rf '${work}'" EXIT
  log "Deploying ${remote} as ${image} (CI passed)"

  mkdir -p "${work}/src"
  g archive "${remote}" | tar -x -C "${work}/src"
  if ! docker build -f "${work}/src/gateway/Dockerfile" -t "${image}" "${work}/src"; then
    mark_bad "${remote}" "docker build failed"
    exit 1
  fi
  docker save "${image}" | k3s ctr images import - >/dev/null

  if apply_release "${remote}" "${tag}" "${work}/release" && healthy; then
    g merge --ff-only --quiet "${remote}"
    record_deployed "${remote}" "${tag}"
    prune_images
    log "Deployed ${remote}"
    exit 0
  fi

  warn "deploy of ${remote} failed: ${LAST_HEALTH_ERROR:-kubectl apply failed}"
  mark_bad "${remote}" "health checks failed after deploy"
  rollback "${work}/rollback" || true
  exit 1
}

main "$@"
