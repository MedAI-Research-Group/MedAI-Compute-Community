package checkpoint_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/checkpoint"
)

func TestVerifiedDownload(t *testing.T) {
	header := `{"__metadata__":{"run":"abc","step":"2","version":"1"},"weight":{"dtype":"F32","shape":[1],"data_offsets":[0,4]}}`
	data := append(append(binary.LittleEndian.AppendUint64(nil, uint64(len(header))), header...), 1, 2, 3, 4)
	b := checkpoint.Index{Selection: checkpoint.Selection{Step: 2}, Run: "abc", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	read := func() io.Reader {
		r, err := checkpoint.Download(t.Context(), bytes.NewReader(data), b)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got, err := io.ReadAll(read()); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	r := read()
	data[len(data)-1] = 5
	if got, err := io.ReadAll(r); err == nil || bytes.Contains(got, []byte{1, 2, 3, 5}) {
		t.Fatal("in-place overwrite passed through")
	}
	if _, err := checkpoint.Download(t.Context(), bytes.NewReader(data), b); err == nil {
		t.Fatal("returned invalid file")
	}
}
