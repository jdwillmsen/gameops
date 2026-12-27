package main

import (
	"encoding/binary"
	"fmt"
)

type chunk struct{ Dim, X, Z int32 }

func (c chunk) String() string { return fmt.Sprintf("%d %d %d", c.Dim, c.X, c.Z) }

// Global keys that are exactly as long as a per-chunk key.
var globalKeys = map[string]bool{"Overworld": true, "mobevents": true, "BiomeData": true, "scoreboard": true}

// parseChunkKey recognises every per-chunk record, x,z[,dim],tag[,index...],
// whatever the tag, so records added by newer versions travel with their chunk.
func parseChunkKey(k []byte) (chunk, bool) {
	var c chunk
	n := len(k)
	if n != 9 && n != 10 && n != 13 && n != 14 && n != 21 {
		return c, false
	}
	printable := true
	for _, b := range k {
		if b < 0x20 || b > 0x7e {
			printable = false
		}
	}
	if printable || globalKeys[string(k)] {
		return c, false
	}
	const limit = 2_000_000
	c.X = int32(binary.LittleEndian.Uint32(k))
	c.Z = int32(binary.LittleEndian.Uint32(k[4:]))
	if c.X < -limit || c.X > limit || c.Z < -limit || c.Z > limit {
		return c, false
	}
	if n >= 13 {
		c.Dim = int32(binary.LittleEndian.Uint32(k[8:]))
		if c.Dim < 0 || c.Dim > 2 {
			return c, false
		}
	}
	return c, true
}

func (c chunk) prefix() []byte {
	k := binary.LittleEndian.AppendUint32(nil, uint32(c.X))
	k = binary.LittleEndian.AppendUint32(k, uint32(c.Z))
	if c.Dim != 0 {
		k = binary.LittleEndian.AppendUint32(k, uint32(c.Dim))
	}
	return k
}

// digestKey lists the actors stored in a chunk.
func (c chunk) digestKey() []byte { return append([]byte("digp"), c.prefix()...) }

// tag returns the record type of a per-chunk key.
func (c chunk) tag(k []byte) byte { return k[len(c.prefix())] }

const (
	tagVersion       = 0x2c
	tagLegacyVersion = 0x76
	tagSubchunk      = 0x2f
	tagBlockEntity   = 0x31
	tagMetaHash      = 0x3f
)
