#!/usr/bin/env bash
# Blocks tracked content matching the operator's gitignored term list.
#
# Run by scripts/install-hooks.sh at pre-commit, commit-msg and pre-push, and by
# `make lint-terms` (--all) before a first push. The list lives in .private/ or
# PRIVATE_TERMS_FILE: one case-insensitive fixed string per line, blank lines and
# `#` comments ignored. A missing or empty list prints a notice and exits 0.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
list="${PRIVATE_TERMS_FILE:-${root}/.private/banned-terms.txt}"
mode="${1:---staged}"

if [[ ! -s "${list}" ]]; then
  echo "private-term scan: term list not found (${list}); skipping"
  exit 0
fi

terms="$(mktemp)"
trap 'rm -f "${terms}"' EXIT
grep -v -E '^[[:space:]]*(#|$)' "${list}" >"${terms}" || true
if [[ ! -s "${terms}" ]]; then
  echo "private-term scan: term list is empty; skipping"
  exit 0
fi

hits=0
report() {
  echo "private-term scan: match in $1"
  hits=1
}

scan_paths() {
  local paths
  paths="$(cat)"
  [[ -z "${paths}" ]] && return 0
  if grep -i -F -f "${terms}" <<<"${paths}" >/dev/null; then
    grep -i -F -f "${terms}" <<<"${paths}" | while read -r p; do echo "  path: ${p}"; done
    report "file paths"
  fi
}

case "${mode}" in
--staged)
  git -C "${root}" diff --cached --name-only --diff-filter=ACMR | scan_paths
  while IFS= read -r f; do
    [[ -z "${f}" ]] && continue
    if git -C "${root}" show ":${f}" 2>/dev/null | grep -I -i -F -f "${terms}" >/dev/null 2>&1; then
      git -C "${root}" show ":${f}" | grep -I -i -n -F -f "${terms}" | sed "s|^|  ${f}:|"
      report "staged file ${f}"
    fi
  done < <(git -C "${root}" diff --cached --name-only --diff-filter=ACMR)
  ;;
--message)
  msg_file="${2:?--message needs a file}"
  if grep -i -F -f "${terms}" "${msg_file}" >/dev/null; then
    report "the commit message"
  fi
  ;;
--push)
  zero="0000000000000000000000000000000000000000"
  while read -r _local_ref local_sha _remote_ref remote_sha; do
    [[ -z "${local_sha:-}" || "${local_sha}" == "${zero}" ]] && continue
    if [[ "${remote_sha}" == "${zero}" ]]; then
      range="${local_sha} --not --remotes"
    else
      range="${remote_sha}..${local_sha}"
    fi
    # shellcheck disable=SC2086
    if git -C "${root}" log --format=%B ${range} | grep -i -F -f "${terms}" >/dev/null; then
      report "commit messages in ${range}"
    fi
    git -C "${root}" ls-tree -r --name-only "${local_sha}" | scan_paths
    if git -C "${root}" grep -I -i -l -F -f "${terms}" "${local_sha}" >/dev/null 2>&1; then
      git -C "${root}" grep -I -i -l -F -f "${terms}" "${local_sha}" | sed 's|^|  |'
      report "tree of ${local_sha}"
    fi
  done
  ;;
--all)
  git -C "${root}" ls-files -co --exclude-standard | scan_paths
  if git -C "${root}" grep --untracked -I -i -n -F -f "${terms}" >/dev/null 2>&1; then
    git -C "${root}" grep --untracked -I -i -n -F -f "${terms}" | sed 's|^|  |'
    report "working tree"
  fi
  if git -C "${root}" rev-parse --verify HEAD >/dev/null 2>&1; then
    if git -C "${root}" log --all -p --format='commit %H%n%B' | grep -i -F -f "${terms}" >/dev/null; then
      report "git history (run: git log --all -p | grep -i -F -f <list>)"
    fi
  fi
  ;;
*)
  echo "usage: $0 [--staged | --message FILE | --push | --all]" >&2
  exit 2
  ;;
esac

if [[ "${hits}" -ne 0 ]]; then
  echo "private-term scan: FAILED — reword or remove the content above"
  exit 1
fi
echo "private-term scan: clean (${mode})"
