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
  <em>Back up, verify and restore Postgres databases that run inside a Docker Compose stack.</em>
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

backitup is a small Go binary for Compose Postgres stacks. It dumps each configured database with `pg_dump -Fc`, copies an optional file bundle, writes a checksummed `manifest.json`, then proves the snapshot restores into a throwaway container before the snapshot counts as good.

One static binary, no runtime dependencies. A YAML file names the Compose project, the databases, the files that belong with them, and where snapshots live.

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
  config/                  # optional file bundle
```

## ⌨️ Command line

```bash
backitup backup  --config backitup.yaml
backitup verify  --config backitup.yaml            # newest snapshot
backitup list    --config backitup.yaml
backitup status  --config backitup.yaml
backitup prune   --config backitup.yaml
backitup restore --config backitup.yaml --snapshot 20260102T030405Z --target-db scratch_check
```

- **`backup`** dumps each target, writes the bundle, then verifies unless `--skip-verify` is set. A skipped verify leaves the snapshot unverified.
- **`verify`** re-proves an existing snapshot: integrity, a disposable container, a restore of every dump, and the configured smoke queries. The snapshot must contain every configured target.
- **`restore`** plans by default. A write requires `--target-db NAME` and always goes into a scratch database. One selected target restores into `NAME`; several targets restore into `NAME_<target>`. An existing scratch database is replaced. The tool refuses a live database name.
- **`prune`** keeps N daily and M weekly snapshots. Unverified snapshots are never pruned, and the newest verified snapshot always survives.

## 🔄 How it works

backitup does three jobs: **backup** copies your live databases, **verify** proves that copy can be loaded again, and **restore** puts a copy into a spare database so you can inspect it before swapping anything live.

### Backup: make a copy

- You ask backitup to run a backup.
- backitup asks the live database whether the stack is running.
- The live database answers yes.
- backitup creates a new dated snapshot folder.
- backitup copies each database from the live database.
- The live database returns the database copy.
- backitup saves the copies and extra files in the snapshot folder.
- backitup writes the contents list and fingerprints.
- backitup runs verify on this snapshot.
- backitup removes older snapshots if allowed.
- backitup tells you the snapshot is ok, or unverified if verify was skipped.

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

- You ask backitup to verify a snapshot.
- backitup asks the snapshot folder whether all files are present and unchanged.
- The snapshot folder answers yes.
- backitup starts a private test container.
- backitup loads each database copy into the throwaway database.
- backitup runs the configured checks.
- The throwaway database reports pass or fail.
- backitup deletes the loaded copies.
- backitup removes the test container.
- backitup tells you verify ok, or verify failed.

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

- You ask backitup to restore, and you name a spare database.
- backitup asks the snapshot folder whether the files are present and unchanged.
- The snapshot folder answers yes.
- backitup shows you the plan.
- backitup asks the live stack whether it is running.
- The live stack answers yes.
- backitup replaces the spare database if it already exists.
- backitup reads the database copy from the snapshot folder.
- backitup loads the copy into the spare database.
- backitup tells you the restore finished.
- You inspect the spare database, then swap only if you decide to.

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
| `targets[]` | One entry per database: name, database, dump file, required extensions and tables, row floors, smoke SQL. |
| `bundle` | Files and secrets stored beside the dumps. Secrets land mode 0600 and are never logged. |
| `verify.image` | Digest-pinned image for the throwaway container. Pin it to the same digest the live stack runs so extensions match. |
| `storage` | Where snapshots, `status.json` and the log live. |
| `retention` | Daily and weekly snapshot counts. |

## 🛡️ Safety properties

- A snapshot only counts as verified when every configured target is present, every dump restored, and every check passed; a failed verify exits non-zero. `--skip-verify` records the snapshot as unverified.
- The verify container is created with `--rm` and `--network none`, publishes no port and mounts no volume, so it cannot reach live data. Restored databases are dropped before the run returns. The container is removed even when verification fails, unless `--keep-container` is set; that flag still drops the restored databases first.
- `restore` refuses to write into a live database. Pass `--target-db` to restore into a scratch database, inspect it, then swap deliberately. A second restore into the same scratch name replaces that scratch database.
- Snapshot, bundle, and restore paths stay inside their intended directories. Symlinks are refused on dump, bundle, checksum, and extract paths, including extract destinations. Database passwords are passed through the environment, not the process argument list.
- Smoke SQL must be a single read-only `SELECT` or `WITH` query. Verify runs those checks in a read-only transaction.
- `status.json` and the manifest are replaced atomically, so a crash leaves the previous good copy in place.
- The tool never uploads anything. Copy the snapshot directory with whatever off-host process you already run.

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
internal/retention/      daily and weekly keep policy
internal/manifest/       checksums and snapshot index
internal/status/         last-run status file
internal/docker/         Compose and container commands
internal/runner/         process runner
internal/safepath/       path confinement
example.yaml
scripts/                 term scan and hook installer
```
