package camera

import (
	"encoding/binary"
	"errors"
	"math"
)

// A reader for the network NBT a sub-chunk carries its block entities in.
// The protocol library's decoder sizes lists by the length the data claims, so
// a few bad bytes can ask it for gigabytes, which no recover catches. This one
// never allocates more than the bytes it was given can fill.

const (
	nbtEnd byte = iota
	nbtByte
	nbtShort
	nbtInt
	nbtLong
	nbtFloat
	nbtDouble
	nbtByteArray
	nbtString
	nbtList
	nbtCompound
	nbtIntArray
	nbtLongArray
)

// Block entities nest a few levels; a chest of shulkers of books is under ten.
const maxNBTDepth = 32

var errNBT = errors.New("camera: malformed block entity data")

type nbtReader struct{ b []byte }

func (r *nbtReader) next(n int) ([]byte, error) {
	if n < 0 || n > len(r.b) {
		return nil, errNBT
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out, nil
}

func (r *nbtReader) byte() (byte, error) {
	b, err := r.next(1)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (r *nbtReader) uvarint() (uint64, error) {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		return 0, errNBT
	}
	r.b = r.b[n:]
	return v, nil
}

func (r *nbtReader) varint() (int64, error) {
	v, n := binary.Varint(r.b)
	if n <= 0 {
		return 0, errNBT
	}
	r.b = r.b[n:]
	return v, nil
}

// length reads an element count. Every element takes at least a byte, so a
// count over what is left is a lie.
func (r *nbtReader) length() (int, error) {
	n, err := r.varint()
	if err != nil || n < 0 || n > int64(len(r.b)) {
		return 0, errNBT
	}
	return int(n), nil
}

func (r *nbtReader) string() (string, error) {
	n, err := r.uvarint()
	if err != nil || n > uint64(len(r.b)) {
		return "", errNBT
	}
	b, err := r.next(int(n))
	return string(b), err
}

// value reads one tag's payload. Arrays are skipped: nothing drawn uses them.
func (r *nbtReader) value(tag byte, depth int) (any, error) {
	switch tag {
	case nbtByte:
		return r.byte()
	case nbtShort:
		b, err := r.next(2)
		if err != nil {
			return nil, err
		}
		return int16(binary.LittleEndian.Uint16(b)), nil
	case nbtInt:
		v, err := r.varint()
		return int32(v), err
	case nbtLong:
		return r.varint()
	case nbtFloat:
		b, err := r.next(4)
		if err != nil {
			return nil, err
		}
		return math.Float32frombits(binary.LittleEndian.Uint32(b)), nil
	case nbtDouble:
		_, err := r.next(8)
		return nil, err
	case nbtString:
		return r.string()
	case nbtByteArray:
		n, err := r.length()
		if err != nil {
			return nil, err
		}
		_, err = r.next(n)
		return nil, err
	case nbtIntArray, nbtLongArray:
		n, err := r.length()
		for i := 0; err == nil && i < n; i++ {
			_, err = r.varint()
		}
		return nil, err
	case nbtList:
		if depth >= maxNBTDepth {
			return nil, errNBT
		}
		of, err := r.byte()
		if err != nil {
			return nil, err
		}
		n, err := r.length()
		if err != nil || (of == nbtEnd && n > 0) {
			return nil, errNBT
		}
		var out []any
		for range n {
			v, err := r.value(of, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case nbtCompound:
		if depth >= maxNBTDepth {
			return nil, errNBT
		}
		out := map[string]any{}
		for {
			t, err := r.byte()
			if err != nil {
				return nil, err
			}
			if t == nbtEnd {
				return out, nil
			}
			name, err := r.string()
			if err != nil {
				return nil, err
			}
			v, err := r.value(t, depth+1)
			if err != nil {
				return nil, err
			}
			out[name] = v
		}
	}
	return nil, errNBT
}

// compound reads the next root compound.
func (r *nbtReader) compound() (map[string]any, error) {
	tag, err := r.byte()
	if err != nil || tag != nbtCompound {
		return nil, errNBT
	}
	if _, err := r.string(); err != nil {
		return nil, err
	}
	v, err := r.value(nbtCompound, 0)
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}
