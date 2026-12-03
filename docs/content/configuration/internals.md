# Download and cache internals

User-facing guarantees and recovery steps live in [downloads and offline use](downloads.md).

## Concurrency and write guarantees

A kernel-backed per-config lock at `.sentiary/<config-filename>.lock` covers fetching, cache publication, and destination writes. Concurrent pulls sharing the same manifest wait until the lock is available; cancellation stops the wait. A process exit releases the lock. The lock file may remain: its presence alone does not indicate an active lock. Do not delete a lock file while another pull may hold it.

Different configs sharing destinations are not coordinated. Avoid overlapping ownership. The cache has a separate process lock around reads, publication, and cleanup, released during network requests. Online and offline previews do not acquire the ownership lock.

All requested exports must succeed before any generated destination changes. The CLI stages files beside their destinations and renames them individually. It retains backups of replaced files, obsolete files, and the ownership manifest until publication succeeds. A write or publication error restores those backups. A process interruption or a failure during rollback can require manual recovery.

## Online pulls and completed sets

The CLI reads `GET /batch/{projectId}/info` to authenticate and obtain the available languages and `termsLastModified`. It reuses bytes only when their SHA-256 checksum, export request and owning set’s timestamp match. The CLI groups distinct cache misses by project. Each group uses one `POST /batch/{projectId}/export` with a `files` array. Each entry has an ID and its format, languages, and selection options. The response carries one multipart file part per successful ID and a final `manifest` field listing successes and errors. The CLI stages the raw bytes and verifies the entire response before publishing a completed cache set or replacing destinations. When project aliases use different credentials for the same project, the CLI authenticates each credential before reusing local files. A formatting-only backend release can leave cached bytes in use until the next project edit.

The CLI publishes a completed set after verifying all exports, writing the destinations, and replacing the ownership manifest. A set records the starting timestamp for each project, so an edit during a download invalidates its files on the next online pull. After upgrading from the old empty-translation policy, run one online pull to populate the new cache before using offline mode.

## Cache location and identity

Precedence: `--cache-dir`, then `SENTIARY_CACHE_DIR`, then `os.UserCacheDir()/sentiary/exports-v1`. Relative overrides are relative to the process working directory.

| OS | Usual default base |
| --- | --- |
| macOS | `$HOME/Library/Caches/sentiary/exports-v1` |
| Linux | `$XDG_CACHE_HOME/sentiary/exports-v1`, otherwise `$HOME/.cache/sentiary/exports-v1` |
| Windows | `%LocalAppData%\sentiary\exports-v1` |

The cache adds a hash of the normalized server URL, then a cache version directory (`v3/`), which stores `objects/` and `sets/` with a `cache.lock`. Identity includes project ID, format, layout, language selection, combined source language, and missing-translation policy. Keys, output names, checkout paths, and destination paths are excluded. Renaming outputs, changing keys, or moving checkouts can reuse exports.

There is one latest completed set per exact export request selection. Replacement removes only objects unreferenced by remaining selections; cleanup is best effort. Sets do not expire automatically. Protect cache contents like generated translations.
