package worldview

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/df-mc/goleveldb/leveldb"
	"github.com/df-mc/goleveldb/leveldb/journal"
)

// A Bedrock server flushes while writes continue, so its log holds batches
// numbered below the sequence the manifest records. Mojang's LevelDB replays
// every one; goleveldb takes them for corruption and passes over them. The
// view therefore gets one log of its own holding every batch the server
// would replay, numbered past the manifest, and goleveldb reads that.

// batchHeader is a logged batch's sequence number and record count.
const batchHeader = 12

type manifest struct{ logNum, prevLogNum, lastSeq uint64 }

// replayLogs writes into view the log standing for every live log of the
// world at dbDir. view already holds the world's manifest and tables, and no
// log: nothing here may write through a link into the world.
func replayLogs(dbDir, view string) (err error) {
	m, err := readManifest(view)
	if err != nil {
		return err
	}
	logs, err := liveLogs(dbDir, m)
	if err != nil || len(logs) == 0 {
		return err
	}
	out, err := os.OpenFile(filepath.Join(view, filepath.Base(logs[len(logs)-1])), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	w := journal.NewWriter(out)
	next := m.lastSeq + 1
	// cut is the log that stopped part-way through a write. Only the log being
	// written can, so no later one may hold writes. Empty ones are left by a
	// crash between starting a log and recording it in the manifest.
	cut := ""
	for _, path := range logs {
		torn, err := readRecords(path, func(b []byte) error {
			if cut != "" {
				return fmt.Errorf("writes follow %s, which is cut short", filepath.Base(cut))
			}
			if len(b) < batchHeader {
				return errors.New("batch is cut short")
			}
			var batch leveldb.Batch
			if err := batch.Load(b[batchHeader:]); err != nil {
				return err
			}
			if count := binary.LittleEndian.Uint32(b[8:]); batch.Len() != int(count) {
				return fmt.Errorf("batch says %d records, holds %d", count, batch.Len())
			}
			seq := max(next, binary.LittleEndian.Uint64(b))
			next = seq + uint64(batch.Len())
			rec, err := w.Next()
			if err != nil {
				return err
			}
			head := binary.LittleEndian.AppendUint64(nil, seq)
			if _, err := rec.Write(append(head, b[8:batchHeader]...)); err != nil {
				return err
			}
			_, err = rec.Write(b[batchHeader:])
			return err
		})
		if err != nil {
			return err
		}
		if torn && cut == "" {
			cut = path
		}
	}
	return w.Close()
}

// liveLogs lists the logs the server would replay, oldest first.
func liveLogs(dir string, m manifest) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type log struct {
		num  uint64
		name string
	}
	var live []log
	for _, e := range entries {
		stem, ok := strings.CutSuffix(e.Name(), ".log")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		n, err := strconv.ParseUint(stem, 10, 64)
		if err == nil && (n >= m.logNum || n == m.prevLogNum) {
			live = append(live, log{n, filepath.Join(dir, e.Name())})
		}
	}
	slices.SortFunc(live, func(a, b log) int { return cmp.Compare(a.num, b.num) })
	paths := make([]string, len(live))
	for i, l := range live {
		paths[i] = l.name
	}
	return paths, nil
}

// readManifest reads what the manifest says about the logs.
func readManifest(dir string) (manifest, error) {
	var m manifest
	current, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil {
		return m, fmt.Errorf("read CURRENT: %w", err)
	}
	_, err = readRecords(filepath.Join(dir, strings.TrimSpace(string(current))), func(b []byte) error {
		var short bool
		num := func() uint64 {
			v, n := binary.Uvarint(b)
			if n <= 0 {
				short, b = true, nil
				return 0
			}
			b = b[n:]
			return v
		}
		str := func() {
			l := num()
			if l > uint64(len(b)) {
				short, b = true, nil
				return
			}
			b = b[l:]
		}
		for len(b) > 0 {
			switch tag := num(); tag {
			case 1: // comparator
				str()
			case 2:
				m.logNum = num()
			case 3: // next file number
				num()
			case 4:
				m.lastSeq = num()
			case 5: // compaction pointer
				num()
				str()
			case 6: // deleted table
				num()
				num()
			case 7: // added table
				num()
				num()
				num()
				str()
				str()
			case 9:
				m.prevLogNum = num()
			default:
				return fmt.Errorf("unknown manifest tag %d", tag)
			}
		}
		if short {
			return errors.New("malformed manifest record")
		}
		return nil
	})
	return m, err
}
