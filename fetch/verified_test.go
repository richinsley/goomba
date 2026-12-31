package fetch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand"
	"testing"
	"testing/iotest"
)

// TestVerifiedReader: it reads like the bytes themselves at every size
// around a block boundary, and returns nothing of a block that changed.
func TestVerifiedReader(t *testing.T) {
	ctx := context.Background()
	for _, size := range []int{0, 1, verifiedBlock - 1, verifiedBlock, verifiedBlock + 1, 3*verifiedBlock + 17} {
		data := make([]byte, size)
		rand.New(rand.NewSource(int64(size))).Read(data)
		v, err := newVerifiedReader(ctx, bytes.NewReader(data), int64(size), sha256Hex(data))
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if err := iotest.TestReader(io.NewSectionReader(v, 0, int64(size)), data); err != nil {
			t.Errorf("size %d: %v", size, err)
		}
	}

	data := bytes.Repeat([]byte("goomba "), verifiedBlock)
	sha := sha256Hex(data)
	v, err := newVerifiedReader(ctx, bytes.NewReader(data), int64(len(data)), sha)
	if err != nil {
		t.Fatal(err)
	}
	data[verifiedBlock+5] ^= 1 // bytes.Reader shares data: a write in place
	b := make([]byte, 10)
	if _, err := v.ReadAt(b, 0); err != nil || v.sawChange() {
		t.Errorf("an unchanged block: %v", err)
	}
	n, err := v.ReadAt(b, verifiedBlock)
	if n != 0 || !errors.Is(err, ErrUnsafeCache) || !v.sawChange() {
		t.Errorf("a changed block: %d bytes, %v", n, err)
	}
	if _, err := newVerifiedReader(ctx, bytes.NewReader(data), int64(len(data)), sha); !errors.Is(err, ErrUnsafeCache) {
		t.Errorf("a changed archive: %v", err)
	}
	if _, err := newVerifiedReader(ctx, bytes.NewReader(data[:9]), 10, sha); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a shortened archive: %v", err)
	}
}
