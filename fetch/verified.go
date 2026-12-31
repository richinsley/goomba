package fetch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"sync"
)

// verifiedBlock is how much of an archive verifiedReader checks at a time.
const verifiedBlock = 64 << 10

// verifiedReader reads an archive that another process may be writing to,
// and returns only bytes that belong to the content with the expected
// sha256. File times cannot promise that: a write updates them before it
// changes the bytes, and on Linux they advance only every few milliseconds.
//
// newVerifiedReader reads the whole file once, checking its sha256 and
// noting the digest of each block; ReadAt then checks each block it reads
// against its digest before returning any of it. ReadAt is safe for
// concurrent use.
type verifiedReader struct {
	r    io.ReaderAt
	size int64
	sums [][sha256.Size]byte

	mu      sync.Mutex
	buf     []byte // block number cur, checked
	cur     int64  // -1 when buf holds none
	changed bool   // a block did not match
}

// newVerifiedReader returns a reader of the size bytes of r, or an
// ErrUnsafeCache error if their sha256 is not sha.
func newVerifiedReader(ctx context.Context, r io.ReaderAt, size int64, sha string) (*verifiedReader, error) {
	v := &verifiedReader{r: r, size: size, cur: -1, buf: make([]byte, 0, verifiedBlock)}
	h := sha256.New()
	for off := int64(0); off < size; off += verifiedBlock {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := v.buf[:min(verifiedBlock, size-off)]
		if err := readFullAt(r, b, off); err != nil {
			return nil, err
		}
		// Both digests are of the same bytes in memory.
		h.Write(b)
		v.sums = append(v.sums, sha256.Sum256(b))
	}
	if hex.EncodeToString(h.Sum(nil)) != sha {
		return nil, fmt.Errorf("%w: archive changed after it was verified", ErrUnsafeCache)
	}
	return v, nil
}

// ReadAt implements io.ReaderAt.
func (v *verifiedReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("%w: negative offset", ErrInvalidInput)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	n := 0
	for n < len(p) {
		if off >= v.size {
			return n, io.EOF
		}
		if err := v.load(off / verifiedBlock); err != nil {
			return n, err
		}
		c := copy(p[n:], v.buf[off%verifiedBlock:])
		n += c
		off += int64(c)
	}
	return n, nil
}

// load makes buf hold block i, checked. The caller holds mu.
func (v *verifiedReader) load(i int64) error {
	if v.cur == i {
		return nil
	}
	v.cur = -1
	off := i * verifiedBlock
	v.buf = v.buf[:min(verifiedBlock, v.size-off)]
	if err := readFullAt(v.r, v.buf, off); err != nil {
		return err
	}
	if sha256.Sum256(v.buf) != v.sums[i] {
		v.changed = true
		return fmt.Errorf("%w: archive changed while it was read", ErrUnsafeCache)
	}
	v.cur = i
	return nil
}

// sawChange reports whether a block did not match its digest.
func (v *verifiedReader) sawChange() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.changed
}

// readFullAt fills b from r at off; a file that ends early is an error.
func readFullAt(r io.ReaderAt, b []byte, off int64) error {
	n, err := r.ReadAt(b, off)
	if n == len(b) {
		return nil
	}
	if err == nil || err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}
