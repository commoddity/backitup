<h1 align="center">
  <a href="https://github.com/commoddity/backitup">
    <picture>
      <source height="56" media="(prefers-color-scheme: dark)" srcset=".github/img/backitup-white.svg">
      <img height="56" alt="backitup" src=".github/img/backitup.svg">
    </picture>
  </a>
  <br>
  <a href="https://github.com/commoddity/backitup/actions/workflows/ci.yml">
    <img alt="CI" src="https://img.shields.io/github/actions/workflow/status/commoddity/backitup/ci.yml?branch=main&style=flat-square&label=%F0%9F%A7%AA%20ci">
  </a>
  <a href="https://github.com/commoddity/backitup/blob/main/LICENSE">
    <img alt="License" src="https://img.shields.io/github/license/commoddity/backitup?style=flat-square&label=%E2%9A%96%EF%B8%8F&color=00ACD7">
  </a>
</h1>

<p align="center">
  <em>Back up, verify and restore Postgres databases and SQLite volumes that run inside a Docker Compose stack.</em>
</p>

<p align="center">
  <a href="#-quickstart"><strong>Quick start</strong></a>
  &nbsp;·&nbsp;
  <a href="#-how-it-works"><strong>How it works</strong></a>
  &nbsp;·&nbsp;
  <a href="#-configuration"><strong>Configuration</strong></a>
</p>

<h3 align="center">
  Written in <a href="https://go.dev/"><img src=".github/img/go.svg" alt="Go" height="28" valign="middle"></a>
</h3>

---

## 📖 About backitup

backitup is a small Go binary for Compose Postgres stacks. It dumps each configured database with `pg_dump -Fc`, copies optional SQLite databases and a file bundle, writes a checksummed `manifest.json`, then proves the snapshot restores before the snapshot counts as good.

A YAML file names the Compose project, the databases, any SQLite volumes, the files that belong with them, and where snapshots live.

---

## 🚀 Quickstart

### 📋 Requirements

- Docker
- Go 1.27.5+
- A running Compose stack whose database service is Postgres

### ▶️ Run

```bash
git clone https://github.com/commoddity/backitup.git
cd backitup
make build
cp example.yaml backitup.yaml   # then edit
./backitup backup --config backitup.yaml
```

Or install the binary:

```bash
go install github.com/commoddity/backitup/cmd/backitup@latest
```

A snapshot lands under the configured `storage.snapshots_dir`, as a UTC-stamped directory:

```
backup/data/snapshots/<UTC-stamp>/
  manifest.json
  postgres/<target>.dump
  sqlite/<name>.db         # optional consistent SQLite copy
  config/                  # optional file bundle
```

## ⌨️ Command line

```bash
backitup backup  --config backitup.yaml
backitup verify  --config backitup.yaml            # newest snapshot
backitup list    --config backitup.yaml
backitup status  --config backitup.yaml
backitup prune   --config backitup.yaml
backitup restore --config backitup.yaml --snapshot 20260102T030405Z --target-db scratch_check --sqlite-dest /tmp/sqlite-scratch
backitup status --config backitup.yaml --check --max-age 14h
```

- **`backup`** dumps each target, copies configured SQLite databases with `VACUUM INTO`, writes the bundle, then verifies unless `--skip-verify` is set. A skipped verify leaves the snapshot unverified. Dump-time row counts are written to the manifest and the log.
- **`verify`** re-proves an existing snapshot: integrity, a disposable container, a restore of every dump, dump-time row-count comparison, SQLite open and checks, and the configured smoke queries. The snapshot must contain every configured target.
- **`restore`** plans by default. A Postgres write requires `--target-db NAME` and always goes into a scratch database. One selected target restores into `NAME`; several targets restore into `NAME_<target>`. An existing scratch database is replaced. The tool refuses a live database name. SQLite writes require `--sqlite-dest DIR` and never overwrite a live volume or bind path.
- **`prune`** keeps snapshots by daily, weekly, and optional intra-day rules. Unverified snapshots are never pruned, and the newest verified snapshot always survives. `--dry-run` prints the decision and the rule for every snapshot.
- **`status --check`** exits 0 only when the last backup succeeded, its snapshot is verified, and it is newer than `--max-age`. It reads `status.json` and the snapshot manifest and does not start Docker.

## 🌐 Backing up a remote stack

Set `remote.host` to run everything from the machine that keeps the snapshots. backitup opens an SSH connection, runs `pg_dump` and the row-count queries inside the remote Compose project, streams the dump into the local snapshot, and verifies it in a throwaway container here. The remote host needs Docker and SSH; it needs no backitup binary, config, verify container or snapshot directory, so a verify never competes with the live service.

```yaml
remote:
  host: prod-host          # an ssh alias, or user@host
  dir: /srv/app            # Compose project directory there
  identity: ~/.ssh/key     # optional; empty uses the ssh config
  env_file: .env           # holds the database password
  db_service: db
  postgres_user: app
  password_env: POSTGRES_PASSWORD
  ssh_port: 22
```

`compose:` is ignored when `remote:` is set. SQLite targets need a local Compose project and are refused in remote mode. Prune, restore and verify all run here against the local snapshot.

## 🔄 How it works

backitup does three jobs: **backup** copies your live databases, **verify** proves that copy can be loaded again, and **restore** puts a copy into a spare database so you can inspect it before swapping anything live.

### Backup: make a copy

```mermaid
sequenceDiagram
    autonumber
    participant You
    participant Tool as backitup
    participant Live as Live database
    participant Snap as Snapshot folder

    You->>Tool: backup
    Tool->>Live: Is the stack running?
    Live-->>Tool: Yes
    Tool->>Snap: Create a new dated folder
    Tool->>Live: Copy each database
    Live-->>Tool: Database copy
    Tool->>Snap: Save copies and extra files
    Tool->>Snap: Write contents list and fingerprints
    Tool->>Tool: Run verify on this snapshot
    Tool->>Snap: Remove older snapshots if allowed
    Tool-->>You: Snapshot ok, or unverified if verify was skipped
```

### Verify: prove the copy works

```mermaid
sequenceDiagram
    autonumber
    participant You
    participant Tool as backitup
    participant Snap as Snapshot folder
    participant Test as Throwaway database

    You->>Tool: verify
    Tool->>Snap: Are all files present and unchanged?
    Snap-->>Tool: Yes
    Tool->>Test: Start a private test container
    Tool->>Test: Load each database copy
    Tool->>Test: Run the configured checks
    Test-->>Tool: Pass or fail
    Tool->>Test: Delete the loaded copies
    Tool->>Test: Remove the test container
    Tool-->>You: Verify ok, or verify failed
```

### Restore: load a copy into a spare database

```mermaid
sequenceDiagram
    autonumber
    participant You
    participant Tool as backitup
    participant Snap as Snapshot folder
    participant Live as Live stack
    participant Spare as Spare database

    You->>Tool: restore, with a spare database name
    Tool->>Snap: Are the files present and unchanged?
    Snap-->>Tool: Yes
    Tool-->>You: Show the plan
    Tool->>Live: Is the stack running?
    Live-->>Tool: Yes
    Tool->>Spare: Replace the spare database if it exists
    Tool->>Snap: Read the database copy
    Tool->>Spare: Load the copy into the spare database
    Tool-->>You: Restore finished
    You->>Spare: Inspect, then swap only if you decide to
```

In short: backup copies, verify rehearses the copy in a sealed test database, and restore loads the copy into a spare database on your stack. The live databases stay untouched unless you later swap by hand.

## ⚙️ Configuration

See [`example.yaml`](example.yaml). The fields that matter:

| Field | Meaning |
| --- | --- |
| `project` | Compose project name the tool may touch. Anything else is refused. |
| `compose.dir` | Directory holding the Compose file and env file. |
| `compose.db_service` | The service that runs Postgres. |
| `compose.password_env` | Env var holding the Postgres password. |
| `remote` | Optional SSH host instead of a local stack: `host`, `dir`, `identity`, `env_file`, `db_service`, `postgres_user`, `password_env`, `ssh_port`. Dumps stream down over SSH and verify runs here. |
| `targets[]` | One entry per database: name, database, dump file, required extensions and tables, optional inventory tables, row floors, smoke SQL, optional count tolerance. |
| `sqlite[]` | One entry per SQLite database: name, `volume` or `path`, file, destination, required tables, row floors, smoke SQL. Copies default to secret mode 0600. |
| `sqlite_helper_image` | Digest-pinned image with `sqlite3` on `PATH`. Needed only when a named volume mountpoint is not readable by the backup user. |
| `bundle` | Files and secrets stored beside the dumps. Secrets land mode 0600 and are never logged. |
| `verify.image` | Digest-pinned image for the throwaway container. Pin it to the same digest the live stack runs so extensions match. |
| `storage` | Where snapshots, `status.json` and the log live. |
| `retention` | `daily_keep` keeps the newest verified snapshot of each UTC day. `weekly_keep` keeps the newest verified snapshot of each ISO week. `intraday_keep` keeps the newest N verified snapshots. A snapshot survives if any enabled rule keeps it. |
| `alert.on_failure` | Command run when a backup or verify fails. Receives `BACKITUP_RESULT` and `BACKITUP_DETAIL` in its environment; a non-zero exit is ignored. |

## 🛡️ Safety properties

- A snapshot only counts as verified when every configured target is present, every dump restored, restored row counts match the dump-time counts, every SQLite copy opens and passes its checks, and every other check passed; a failed verify exits non-zero. `--skip-verify` records the snapshot as unverified.
- The verify container is created with `--rm` and `--network none`, publishes no port and mounts no volume, so it cannot reach live data. Restored databases are dropped before the run returns. The container is removed even when verification fails, unless `--keep-container` is set; that flag still drops the restored databases first.
- `restore` refuses to write into a live database. Pass `--target-db` to restore into a scratch database, inspect it, then swap deliberately. A second restore into the same scratch name replaces that scratch database. SQLite restore refuses a live volume or bind path and writes only to `--sqlite-dest`.
- Snapshot, bundle, SQLite, and restore paths stay inside their intended directories. Absolute host paths and `..` escapes are refused. Symlinks are refused on dump, bundle, SQLite, checksum, and extract paths, including extract destinations. Database passwords are passed through the environment, not the process argument list.
- Smoke SQL must be a single read-only `SELECT` or `WITH` query. Verify runs those checks in a read-only transaction.
- `status.json` and the manifest are replaced atomically, so a crash leaves the previous good copy in place.
- The tool never uploads anything. Copy the snapshot directory with whatever off-host process you already run. `storage.archive` is rejected so a config cannot imply an offsite copy.

## Retention

0.1.1 kept the newest verified snapshot of each UTC day. With backups at 08:00 and 20:00, the morning restore point is pruned when the evening run succeeds. That daily-bucket rule is still the default.

Set `retention.intraday_keep` to keep intra-day restore points. For twice-daily backups, `intraday_keep: 14` keeps seven days of morning and evening snapshots. `weekly_keep` still keeps older weekly restore points. A snapshot survives if any enabled rule keeps it.

## Status

`status.json` records `last_backup` and `last_run`. A later `verify`, `restore`, or `prune` updates `last_run` and leaves `last_backup` in place. `backitup status --check --max-age 14h` is the timer and monitor probe.

## 🧭 Design notes

The verify and retention behaviour here follows patterns proven in an earlier private backup pipeline: three consecutive `pg_isready` successes before a restore, a digest-pinned throwaway image, atomic status writes, and retention that never prunes the newest or an unverified snapshot. No code is shared.

## 🛠️ Development

```bash
make test
make lint
make build
make release-patch   # v0.1.0 -> v0.1.1, then push the tag
make release-minor   # v0.1.0 -> v0.2.0, then push the tag
```

A pushed `v*` tag starts the release workflow, which publishes the binaries.

## 📄 License

MIT License. See [LICENSE](LICENSE).

## 📁 Repository

```
cmd/backitup/            CLI
internal/backup/         snapshot writer
internal/verify/         throwaway-container restore proof
internal/restore/        restore plans and scratch restores
internal/config/         YAML config
internal/retention/      daily, weekly, and intra-day keep policy
internal/manifest/       checksums and snapshot index
internal/status/         last-backup and last-run status file
internal/sqlite/         consistent SQLite copy and checks
internal/docker/         Compose and container commands
internal/runner/         process runner
internal/safepath/       path confinement
example.yaml
scripts/                 term scan and hook installer
```
