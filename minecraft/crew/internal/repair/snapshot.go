package repair

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jdwillmsen/gameops/minecraft/crew/internal/arena"
)

// Snapshotter copies the lab server's world database to a local directory
// without touching a block. It uses the server's own backup protocol: `save
// hold` flushes pending chunk writes and pauses the world's file writes, `save
// query` says when the files are stable and how many bytes of each are valid,
// the copy is a tar of the db directory streamed from the container, each file
// is cut back to its listed length, and `save resume` follows, unless the
// server has shown that the hold is not this copy's. Recent block changes can
// still be missing from the copy, which is what Settler is for.
type Snapshotter struct {
	Console arena.Console
	// Tar starts a process that writes a tar of the world's db directory
	// (entries named db/<file>) to stdout.
	Tar   []string
	Sleep func(time.Duration)
	// Start runs the Tar command and streams its stdout until ctx ends;
	// tests replace it.
	Start func(ctx context.Context, args []string, stdout io.Writer) error
	Now   func() time.Time
	// Retrying, when set, hears about a failed copy that is about to be redone.
	Retrying func(err error)
}

// Snapshot is a fetched copy of the world database.
type Snapshot struct {
	Dir string    // the db directory
	At  time.Time // when the copy finished
}

// holdTries bounds how often `save query` is asked whether the files are ready.
const holdTries = 30

// queryLimit is how long after `save hold` the asking goes on, however the
// console answers, since saving stays paused meanwhile. The ask under way when
// it passes can add one reply wait, about 90 s in all.
const queryLimit = 80 * time.Second

// ErrSnapshotNotReady is returned when the server never reported its files
// stable. Nothing was copied and saving was resumed.
var ErrSnapshotNotReady = errors.New("repair: server did not report the world files ready to copy")

// copyTries bounds how often a copy is redone when a file changed under tar.
const copyTries = 3

var errResume = errors.New("repair: save resume failed, saving may still be held")

var errFileChanged = errors.New("repair: a world file changed while tar read it")

var errHeld = errors.New("repair: world saving is already paused, so nothing was copied and save resume was not sent: " +
	"run this again once the other job has finished (if none is running, send `save resume` from the server console)")

var errHoldEnded = errors.New("repair: the save hold ended during the copy (saving was resumed by someone else, or the server restarted), " +
	"so nothing was copied and save resume was not sent: run this again once no other job is running")

// Server lines that bear on whose hold is in force.
const (
	holdStarted   = "Saving..."
	filesReady    = "Data saved. Files are now ready to be copied."
	serverStarted = "Server started."
)

// saveHold is what the server has shown about the hold one copy sent. Replies
// name no sender and nothing says who holds, so it rests on lines that would not
// be there if the hold were still this copy's. A release followed by another
// job's hold, with no such line in a reply to this copy, goes unseen.
type saveHold struct {
	taken bool // the server acknowledged it
}

// ended reports why, going by a reply to `save query`, no resume may be sent.
// A refusal after our hold was acknowledged is some other job's, which took
// nothing.
func (h saveHold) ended(out string) error {
	switch {
	case !h.taken && arena.SaveRefused(out):
		return errHeld
	case arena.ResumeConfirmed(out), arena.ServerSaid(out, serverStarted),
		h.taken && arena.ServerSaid(out, holdStarted):
		return errHoldEnded
	}
	return nil
}

// doubts reports whether a refused resume's reply leaves it unsafe to send
// another, since that one could end a hold taken in between.
func (h saveHold) doubts(out string) bool {
	return !h.taken && arena.SaveRefused(out) || arena.ServerSaid(out, holdStarted) ||
		arena.ServerSaid(out, filesReady) || arena.ServerSaid(out, serverStarted)
}

// Fetch writes the db directory into dest, replacing any earlier db/ there.
// Cancelling ctx stops the poll or the copy; saving is resumed either way. When
// another job already has saving paused, nothing is copied or resumed.
//
// A copy that failed only because a file changed under tar is redone from a
// new hold, since the listed lengths belong to the hold they came from.
func (s Snapshotter) Fetch(ctx context.Context, dest string) (Snapshot, error) {
	sleep := s.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	for try := 1; ; try++ {
		snap, err := s.fetchOnce(ctx, dest)
		// A failed resume leaves saving in an unknown state; holding it again
		// could hide that.
		if !errors.Is(err, errFileChanged) || errors.Is(err, errResume) || ctx.Err() != nil {
			return snap, err
		}
		if try == copyTries {
			return Snapshot{}, fmt.Errorf("repair: gave up copying the world after %d tries: %w", try, err)
		}
		if s.Retrying != nil {
			s.Retrying(err)
		}
		sleep(time.Second)
	}
}

// fetchOnce is one hold, copy and resume.
func (s Snapshotter) fetchOnce(ctx context.Context, dest string) (snap Snapshot, err error) {
	sleep := s.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	start := s.Start
	if start == nil {
		start = runTar
	}
	now := s.Now
	if now == nil {
		now = time.Now
	}
	held := now()
	reply, holdErr := s.Console.Exec("save hold")
	if arena.SaveRefused(reply) {
		return Snapshot{}, errHeld
	}
	hold := saveHold{taken: arena.ServerSaid(reply, holdStarted)}
	var late *arena.Unanswered
	errors.As(holdErr, &late)
	// ended, once set, means there is no hold of this copy's left to resume.
	var ended error
	// A late reply is logged between its own command's markers, so no later
	// command shows it.
	readLate := func() {
		if late == nil {
			return
		}
		reply, err := late.Again()
		if err != nil {
			return
		}
		late = nil
		if arena.SaveRefused(reply) {
			ended = errHeld
		}
		hold.taken = hold.taken || arena.ServerSaid(reply, holdStarted)
	}
	// A failed hold may still have reached the server, so resume either way.
	defer func() {
		if ended != nil {
			return
		}
		if readLate(); ended != nil {
			err = errors.Join(err, ended)
			return
		}
		var out string
		var rerr error
		doubted := false
		arena.RetryResume(sleep, func() bool {
			// An unanswered resume is waited for and not sent again: a late
			// one still runs, and only its answer is missing. One answered
			// without confirmation may have been refused, so it is repeated
			// while nothing puts the hold in doubt.
			out, rerr = arena.ExecPatiently(s.Console, "save resume")
			if rerr != nil || arena.ResumeConfirmed(out) {
				return true
			}
			doubted = hold.doubts(out)
			return doubted
		})
		if rerr == nil && !arena.ResumeConfirmed(out) {
			rerr = fmt.Errorf("server said %q", strings.TrimSpace(out))
			if doubted {
				rerr = fmt.Errorf("%w; not sent again, as another job or a restart may have ended this copy's hold: check that saving is on", rerr)
			}
		}
		if rerr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", errResume, rerr))
		}
		if err != nil && (late != nil || holdErr != nil && !errors.Is(holdErr, arena.ErrNoReply)) {
			err = fmt.Errorf("%w (nothing showed that save hold took, so the save resume sent for it may have ended another job's)", err)
		}
	}()
	// An unanswered hold is still queued, and `save query` says whether it took.
	if holdErr != nil && !errors.Is(holdErr, arena.ErrNoReply) {
		return Snapshot{}, fmt.Errorf("repair: save hold: %w", holdErr)
	}
	var lengths map[string]int64
	for i := 0; i < holdTries && lengths == nil && now().Sub(held) < queryLimit; i++ {
		if err = ctx.Err(); err != nil {
			return Snapshot{}, fmt.Errorf("repair: snapshot cancelled: %w", err)
		}
		out, qerr := s.Console.Exec("save query")
		// No answer is asked for again, as "not ready yet" is.
		if qerr != nil && !errors.Is(qerr, arena.ErrNoReply) {
			return Snapshot{}, fmt.Errorf("repair: save query: %w", qerr)
		}
		if qerr == nil {
			// The server runs commands in order, so a late hold is answered by now.
			if readLate(); ended == nil {
				ended = hold.ended(out)
			}
			if ended != nil {
				return Snapshot{}, ended
			}
		}
		// The ready line and the file list can arrive in separate log reads;
		// asking again repeats both.
		if strings.Contains(strings.ToLower(out), "ready to be copied") {
			lengths = ParseSaveQuery(out)
		}
		if lengths == nil {
			sleep(time.Second)
		}
	}
	if lengths == nil {
		return Snapshot{}, fmt.Errorf("%w: gave up %s after save hold", ErrSnapshotNotReady, now().Sub(held).Round(time.Second))
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		cerr := start(ctx, s.Tar, pw)
		if onlyFileChanged(cerr) {
			cerr = fmt.Errorf("%w: %w", errFileChanged, cerr)
		}
		pw.CloseWithError(cerr)
		done <- cerr
	}()
	if err = extractDB(pr, dest); err != nil {
		_, _ = io.Copy(io.Discard, pr)
		<-done
		return Snapshot{}, discardCopy(dest, err)
	}
	// tar.Reader stops at the end-of-archive marker; the writer still has the
	// trailer blocks to send and blocks on the pipe until they are drained.
	_, _ = io.Copy(io.Discard, pr)
	if err = <-done; err != nil {
		return Snapshot{}, discardCopy(dest, fmt.Errorf("repair: copy world: %w", err))
	}
	dir := filepath.Join(dest, "db")
	if err = truncateToListed(dir, lengths); err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Dir: dir, At: now()}, nil
}

// discardCopy removes a failed copy so that nothing reads part of a world.
func discardCopy(dest string, err error) error {
	return errors.Join(err, os.RemoveAll(filepath.Join(dest, "db")))
}

// onlyFileChanged says tar failed for no other reason than a file changing
// while it was read. Any other line of its error output means the copy is bad
// in a way a second try is not known to fix.
func onlyFileChanged(err error) bool {
	if err == nil {
		return false
	}
	out, ok := strings.CutPrefix(err.Error(), "exit status 1: ")
	if !ok {
		return false
	}
	changed := false
	for _, line := range strings.Split(out, "\n") {
		switch line = strings.TrimSpace(line); {
		case strings.HasPrefix(line, "tar: ") && strings.HasSuffix(line, ": file changed as we read it"):
			changed = true
		case line == "", line == "command terminated with exit code 1",
			// kubectl's notice for a pod with more than one container.
			strings.HasPrefix(line, "Defaulted container "):
		default:
			return false
		}
	}
	return changed
}

// ParseSaveQuery reads the file list from a `save query` reply: entries of
// `<path>:<bytes>` separated by commas, on one line or several. It returns the
// valid length per base name, or nil when the reply lists none.
func ParseSaveQuery(reply string) map[string]int64 {
	out := map[string]int64{}
	for _, tok := range strings.FieldsFunc(reply, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		tok = strings.TrimSpace(tok)
		i := strings.LastIndex(tok, ":")
		if i < 0 {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(tok[i+1:]), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		name := path.Base(strings.TrimSpace(tok[:i]))
		// A log prefix such as "[INFO] " leaves a space before the first path.
		if j := strings.LastIndex(name, " "); j >= 0 {
			name = name[j+1:]
		}
		if name == "" || name == "." || name == "/" {
			continue
		}
		out[name] = n
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isDBFile(name string) bool {
	return strings.HasSuffix(name, ".ldb") || strings.HasSuffix(name, ".log") ||
		strings.HasPrefix(name, "MANIFEST") || name == "CURRENT"
}

// truncateToListed cuts each listed file to the length the server vouched for
// (the tail past it may be a write that began after the hold). A listed
// database file that is missing or shorter than listed means the copy is not
// the snapshot; listed names that are not database files are ignored.
func truncateToListed(dir string, lengths map[string]int64) error {
	for name, n := range lengths {
		if !isDBFile(name) {
			continue
		}
		p := filepath.Join(dir, name)
		fi, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("repair: listed file %s is missing from the copy", name)
		}
		if fi.Size() < n {
			return fmt.Errorf("repair: %s is %d bytes in the copy but the server listed %d", name, fi.Size(), n)
		}
		if fi.Size() > n {
			if err := os.Truncate(p, n); err != nil {
				return err
			}
		}
	}
	return nil
}

func runTar(ctx context.Context, args []string, stdout io.Writer) error {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdout = stdout
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// dbEntryName returns the file name of a db/<file> tar entry. Only regular
// files directly under db/ are accepted, so a symlink, an absolute or
// climbing path, or a nested name is refused rather than followed.
func dbEntryName(h *tar.Header) (string, error) {
	bad := fmt.Errorf("repair: unexpected entry %q in world tar", h.Name)
	if h.Typeflag != tar.TypeReg || path.IsAbs(h.Name) || filepath.IsAbs(h.Name) {
		return "", bad
	}
	dir, name := path.Split(path.Clean(h.Name))
	if dir != "db/" || name == "" || name == "." || strings.ContainsAny(name, `/\`) {
		return "", bad
	}
	return name, nil
}

// extractDB unpacks a tar of db/<file> entries into dest/db, first emptying
// any db/ left there by an earlier copy so files of two snapshots never mix.
// Anything else in the tar, a path that climbs out or a nested name, is
// refused: the stream comes from a container.
func extractDB(r io.Reader, dest string) error {
	db := filepath.Join(dest, "db")
	if err := os.RemoveAll(db); err != nil {
		return err
	}
	if err := os.MkdirAll(db, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("repair: read world tar: %w", err)
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		name, err := dbEntryName(h)
		if err != nil {
			return err
		}
		if strings.Contains(name, "..") {
			return fmt.Errorf("repair: unexpected entry %q in world tar", h.Name)
		}
		target := filepath.Join(db, name)
		if rel, err := filepath.Rel(db, target); err != nil || rel != name {
			return fmt.Errorf("repair: unexpected entry %q in world tar", h.Name)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(f, tr)
		if err := errors.Join(cerr, f.Close()); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("repair: world tar held no files")
	}
	return nil
}
