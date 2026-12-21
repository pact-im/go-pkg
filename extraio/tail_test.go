package extraio

import (
	"bytes"
	"testing"
	"testing/iotest"
)

func TestTailReader(t *testing.T) {
	testCases := []struct {
		Data []byte
		Size uint
	}{
		{
			Data: nil,
			Size: 0,
		},
		{
			Data: []byte{1},
			Size: 0,
		},
		{
			Data: []byte{},
			Size: 1,
		},
		{
			Data: []byte{1},
			Size: 1,
		},
		{
			Data: []byte{1, 2},
			Size: 1,
		},
		{
			Data: []byte{1, 2, 3, 4, 5},
			Size: 3,
		},
		{
			Data: []byte{1, 2, 3, 4, 5},
			Size: 7,
		},
	}
	for _, tc := range testCases {
		runTestTailReader(t, tc.Data, tc.Size)
	}
}

func runTestTailReader(t testing.TB, data []byte, n uint) {
	t.Helper()
	var head, tail []byte
	switch {
	case n == 0:
		head, tail = data, nil
	case n >= uint(len(data)):
		head, tail = nil, data
	default:
		i := uint(len(data)) - n
		head, tail = data[:i], data[i:]
	}

	tr := NewTailReader(bytes.NewReader(data), n)

	if err := iotest.TestReader(tr, head); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(tail, tr.Tail()) {
		t.Fatalf("expected %v, got %v", tail, tr.Tail())
	}
}
