package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
)

const (
	blockSize  = 32768
	headerSize = 7
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// readRecords reads a LevelDB log or manifest. A write that never finished, at
// the very end of the file, is left out as the server leaves it out. Damage
// with anything after it is refused: skipping it would silently lose writes.
func readRecords(path string, f func([]byte) error) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var rec []byte
	open := false
	for pos := 0; pos < len(data); {
		left := blockSize - pos%blockSize
		if left < headerSize {
			pos += left
			continue
		}
		if len(data)-pos < headerSize {
			break
		}
		sum := binary.LittleEndian.Uint32(data[pos:])
		n := int(binary.LittleEndian.Uint16(data[pos+4:]))
		kind := data[pos+6]
		bad := func(why string) error {
			return fmt.Errorf("%s: damaged record at byte %d (%s)", path, pos, why)
		}
		if sum == 0 && n == 0 && kind == 0 {
			if allZero(data[pos:]) {
				break
			}
			return bad("zeros followed by data")
		}
		if headerSize+n > left {
			return bad("longer than its block")
		}
		end := pos + headerSize + n
		if end > len(data) {
			break
		}
		crc := crc32.Checksum(data[pos+6:end], castagnoli)
		if (crc>>15|crc<<17)+0xa282ead8 != sum {
			if allZero(data[end:]) {
				break
			}
			return bad("checksum")
		}
		payload := data[pos+headerSize : end]
		pos = end
		switch {
		case kind == 1 && !open:
			if err := f(payload); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		case kind == 2 && !open:
			rec, open = append(rec[:0], payload...), true
		case kind == 3 && open:
			rec = append(rec, payload...)
		case kind == 4 && open:
			open = false
			if err := f(append(rec, payload...)); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		default:
			return errors.New(path + ": record fragments out of order")
		}
	}
	return nil
}
