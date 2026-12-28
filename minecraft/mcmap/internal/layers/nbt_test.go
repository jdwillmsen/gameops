package layers

import (
	"bytes"
	"errors"
	"testing"
)

func TestPayloadSizeMeasuresEveryType(t *testing.T) {
	tests := []struct {
		name string
		tag  byte
		body []byte
	}{
		{"byte", tagByte, []byte{42}},
		{"short", tagShort, []byte{0x08, 0x00}},
		{"int", tagInt, []byte{0x01, 0x00, 0x00, 0x00}},
		{"long", tagLong, []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}},
		{"float", tagFloat, []byte{0x00, 0x00, 0x80, 0x3F}},
		{"double", tagDouble, []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xF0, 0x3F}},
		{"string abc", tagString, []byte{0x03, 0x00, 'a', 'b', 'c'}},
		{"empty string", tagString, []byte{0x00, 0x00}},
		{"byte array of 3", tagByteArray, []byte{0x03, 0x00, 0x00, 0x00, 1, 2, 3}},
		{"int array of 2", tagIntArray, []byte{0x02, 0x00, 0x00, 0x00, 1, 0, 0, 0, 2, 0, 0, 0}},
		{"long array of 2", tagLongArray, []byte{0x02, 0x00, 0x00, 0x00, 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0}},
		{"empty int array", tagIntArray, []byte{0x00, 0x00, 0x00, 0x00}},
		{"list of 2 bytes", tagList, []byte{tagByte, 2, 0, 0, 0, 1, 2}},
		{"list of 2 shorts", tagList, []byte{tagShort, 2, 0, 0, 0, 1, 0, 2, 0}},
		{"list of 2 longs", tagList, []byte{tagLong, 2, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0}},
		{"list of 2 strings", tagList, []byte{tagString, 2, 0, 0, 0, 1, 0, 'a', 3, 0, 'b', 'c', 'd'}},
		{"list of 2 int arrays", tagList, []byte{tagIntArray, 2, 0, 0, 0, 1, 0, 0, 0, 7, 0, 0, 0, 0, 0, 0, 0}},
		{"empty list with element tagEnd", tagList, []byte{tagEnd, 0, 0, 0, 0}},
		{"list of 2 compounds", tagList, []byte{tagCompound, 2, 0, 0, 0, tagEnd, tagShort, 1, 0, 'n', 2, 0, tagEnd}},
		{"compound with byte a and string b", tagCompound, []byte{tagByte, 1, 0, 'a', 99, tagString, 1, 0, 'b', 1, 0, 'x', tagEnd}},
		{"empty compound", tagCompound, []byte{tagEnd}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// What follows a value in a real record must not be counted.
			got, err := payloadSize(tt.tag, append(tt.body, bytes.Repeat([]byte{0xEE}, 64)...), 1)
			if err != nil || got != len(tt.body) {
				t.Errorf("payloadSize = %d, %v, want %d", got, err, len(tt.body))
			}
		})
	}
}

func TestPayloadSizeRefusesBrokenData(t *testing.T) {
	tests := []struct {
		name string
		tag  byte
		body []byte
	}{
		{"short with 1 byte", tagShort, []byte{0x08}},
		{"long with 7 bytes", tagLong, []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}},
		{"string with 1 byte", tagString, []byte{0x05}},
		{"string whose length is 5 with 2 bytes of text", tagString, []byte{0x05, 0x00, 'a', 'x'}},
		{"byte array with 3 bytes in total", tagByteArray, []byte{0x02, 0x00, 0x00}},
		{"int array with count -1", tagIntArray, []byte{0xFF, 0xFF, 0xFF, 0xFF}},
		{"long array with count 2 and only 8 bytes of data", tagLongArray, []byte{0x02, 0x00, 0x00, 0x00, 1, 0, 0, 0, 0, 0, 0, 0}},
		{"list with 4 bytes in total", tagList, []byte{tagByte, 2, 0, 0}},
		{"list with count -1", tagList, []byte{tagByte, 0xFF, 0xFF, 0xFF, 0xFF}},
		{"list with element tagEnd and count 1", tagList, []byte{tagEnd, 1, 0, 0, 0}},
		{"list of 3 shorts with only 4 bytes of data", tagList, []byte{tagShort, 3, 0, 0, 0, 0, 1, 0, 2}},
		{"list of 2 strings with only one present", tagList, []byte{tagString, 2, 0, 0, 0, 1, 0, 'a'}},
		{"compound without the closing tagEnd", tagCompound, []byte{tagByte, 1, 0, 'a', 1}},
		{"unknown tag 13", 13, []byte{}},
		{"list whose element tag is 13 with count 1", tagList, []byte{13, 1, 0, 0, 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := payloadSize(tt.tag, tt.body, 1)
			if !errors.Is(err, errNBT) {
				t.Errorf("payloadSize() error = %v, want error wrapping errNBT", err)
			}
		})
	}
}

func TestPayloadSizeRefusesDeepNesting(t *testing.T) {
	nested := func(levels int) []byte {
		outer := bytes.Repeat([]byte{tagList, 1, 0, 0, 0}, levels)
		return append(outer, tagByte, 0, 0, 0, 0)
	}
	shallow := nested(5)
	if got, err := payloadSize(tagList, shallow, 1); err != nil || got != len(shallow) {
		t.Errorf("5 levels: payloadSize = %d, %v, want %d", got, err, len(shallow))
	}
	if _, err := payloadSize(tagList, nested(maxDepth+5), 1); !errors.Is(err, errNBT) {
		t.Errorf("%d levels: err = %v, want %v", maxDepth+5, err, errNBT)
	}
}
