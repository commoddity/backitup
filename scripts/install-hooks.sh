#!/usr/bin/env bash
# Installs this repo's git hooks, so a clone without lefthook still refuses a
# commit that names the operator's private material. Idempotent; run by `make hooks`.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
hooks="$(git -C "${root}" rev-parse --git-path hooks)"
scan="${root}/scripts/check-private-terms.sh"

if [[ ! -x "${scan}" ]]; then
  echo "install-hooks: ${scan} is missing or not executable" >&2
  exit 1
fi

mkdir -p "${hooks}"

write_hook() {
  local name="$1" body="$2"
  printf '#!/usr/bin/env bash\nset -euo pipefail\n%s\n' "${body}" >"${hooks}/${name}"
  chmod +x "${hooks}/${name}"
  echo "install-hooks: wrote ${hooks}/${name}"
}

write_hook pre-commit '"$(git rev-parse --show-toplevel)"/scripts/check-private-terms.sh --staged'
write_hook commit-msg '"$(git rev-parse --show-toplevel)"/scripts/check-private-terms.sh --message "$1"'
write_hook pre-push '"$(git rev-parse --show-toplevel)"/scripts/check-private-terms.sh --push'

echo "install-hooks: done"
