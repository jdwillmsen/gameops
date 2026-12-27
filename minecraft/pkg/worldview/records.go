package worldview

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
)

// A LevelDB log or manifest is a run of 32 KiB blocks of records, each a
// checksum, a length, a kind and a payload.
const (
	blockSize  = 32768
	headerSize = 7

	fullRecord   = 1
	firstRecord  = 2
	middleRecord = 3
	lastRecord   = 4
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// readRecords reads a LevelDB log or manifest. It is goleveldb's job done
// strictly, because goleveldb passes over what it cannot read and a reader
// would not know writes were missing.
//
// torn reports a write at the very end of the file that never finished, which
// is left out. Damage with a readable record after it is an error.
func readRecords(path string, f func([]byte) error) (torn bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	var joined []byte
	open := false
	for pos := 0; pos < len(data); {
		left := blockSize - pos%blockSize
		if left < headerSize {
			pos += left
			continue
		}
		if len(data)-pos < headerSize {
			return true, nil
		}
		kind, n := data[pos+6], int(binary.LittleEndian.Uint16(data[pos+4:]))
		damaged := func(why string) error {
			return fmt.Errorf("%s: damaged record at byte %d (%s)", path, pos, why)
		}
		if binary.LittleEndian.Uint32(data[pos:]) == 0 && n == 0 && kind == 0 {
			if allZero(data[pos:]) {
				return true, nil
			}
			return false, damaged("zeros followed by data")
		}
		if headerSize+n > left {
			return false, damaged("longer than its block")
		}
		end := pos + headerSize + n
		if end > len(data) {
			// A length that was itself damaged looks the same as a write
			// that stopped, apart from the records still standing after it.
			if holdsRecord(data, pos+1) {
				return false, damaged("longer than the file")
			}
			return true, nil
		}
		if !checksumOK(data[pos:end]) {
			if allZero(data[end:]) {
				return true, nil
			}
			return false, damaged("checksum")
		}
		payload := data[pos+headerSize : end]
		pos = end
		switch {
		case kind == fullRecord && !open:
			err = f(payload)
		case kind == firstRecord && !open:
			joined, open = append(joined[:0], payload...), true
		case kind == middleRecord && open:
			joined = append(joined, payload...)
		case kind == lastRecord && open:
			joined, open = append(joined, payload...), false
			err = f(joined)
		default:
			return false, fmt.Errorf("%s: record fragments out of order before byte %d", path, end)
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
	}
	return open, nil
}

func checksumOK(record []byte) bool {
	crc := crc32.Checksum(record[6:], castagnoli)
	return (crc>>15|crc<<17)+0xa282ead8 == binary.LittleEndian.Uint32(record)
}

// holdsRecord reports whether an intact record starts anywhere from pos on.
func holdsRecord(data []byte, pos int) bool {
	for ; pos+headerSize <= len(data); pos++ {
		kind, n := data[pos+6], int(binary.LittleEndian.Uint16(data[pos+4:]))
		end := pos + headerSize + n
		if kind >= fullRecord && kind <= lastRecord && end <= len(data) &&
			pos%blockSize+headerSize+n <= blockSize && checksumOK(data[pos:end]) {
			return true
		}
	}
	return false
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
