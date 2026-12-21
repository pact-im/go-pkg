// Package atomicfile creates and modifies files atomically so concurrent
// readers observe either the previous contents or the complete new contents,
// never a partial write.
//
// Two entry-point styles mirror [os] and [os.Root]:
//
//   - [WriteFile], [Create], and [Open] operate on OS paths.
//   - [InRoot] wraps an [*os.Root] in a lightweight [Root] value exposing the
//     same methods confined to that directory tree.
//
// # Filesystem semantics
//
// Parent directories must already exist and be writable, even when replacing
// an existing file. If the destination already exists, it must be a regular
// file (directories, symbolic links, and other special files are rejected with
// [*NotRegularError]).
//
// Replacement swaps in a new inode via a temporary sibling file in the same
// directory:
//
//   - Existing hard links to the destination remain attached to the old inode.
//   - Readers that already opened the previous file keep reading it until they
//     reopen the path.
//   - Regular permission bits (0o777) of an existing file are preserved unless
//     overridden with [File.Chmod]; new files use perm (masked by umask on
//     Unix like [os.WriteFile]). Ownership, special mode bits, ACLs, extended
//     attributes, and timestamps are not guaranteed to be preserved.
//   - Abnormal termination (such as SIGKILL or power loss) before [File.Commit]
//     or [File.Abort] may leave a hidden temporary file in the parent
//     directory.
//
// [Open] stages a copy of an existing regular file, using copy-on-write cloning
// when supported by the OS and filesystem and falling back to copying the
// contents otherwise. Without copy-on-write, staging an existing file requires
// extra space on the destination filesystem proportional to the file size until
// [File.Commit] or [File.Abort] completes.
//
// # Concurrency
//
// Callers updating the same path concurrently must coordinate externally.
// Because replacement creates a new inode, advisory locks (such as flock) held
// on the target file itself do not serialize concurrent updates.
//
// # Durability
//
// Like [os.WriteFile], [File.Commit] makes the new contents visible without
// syncing the file or its parent directory to storage.
//
// For crash-consistent contents, call [File.Sync] before [File.Commit] (and
// abort if Sync fails) so the file data reaches storage before the rename. On
// Unix, persisting the directory entry itself also requires syncing the parent
// directory after [File.Commit]. Because POSIX rename publishes the new file
// before the parent directory can be synced, a crash in that window can still
// revert the path after a reader has observed the replacement; applications
// requiring ACID durability should use a transactional storage engine.
//
// For background on filesystem crash-consistency behavior, see [Files are hard]
// and [All File Systems Are Not Created Equal].
//
// # Platform behavior
//
// On Windows, replacing an existing read-only regular file is supported, path
// cleaning for [Root] methods follows [os.Root], and [File.Commit] fails if the
// destination is held open without FILE_SHARE_DELETE.
//
// [Files are hard]: https://danluu.com/file-consistency/
// [All File Systems Are Not Created Equal]: https://www.usenix.org/conference/osdi14/technical-sessions/presentation/pillai
package atomicfile
