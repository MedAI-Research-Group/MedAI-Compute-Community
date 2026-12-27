package experimentexport_test

import (
	"bytes"
	"encoding/csv"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/service/experimentexport"
)

func TestMetrics(t *testing.T) {
	var buf bytes.Buffer
	w := experimentexport.NewCSV(&buf)
	w.Sample("run", " =1+1", "dice", "val", "7", "", 1700000000000, "0.75")
	w.Sample("run", "对照", "gpu", "", "", "2", 1700000000100, "")
	if err := w.Finish(); err != nil {
		t.Fatal(err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil || len(rows) != 3 || rows[1][1] != "' =1+1" || rows[1][2] != "TensorBoard" || rows[1][4] != "ratio" || rows[1][8] != "1700000000000" || rows[2][2] != "Compute" || rows[2][4] != "percent" || rows[2][9] != "" {
		t.Fatal(rows, err)
	}
}
