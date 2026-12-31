package resourceadmin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	lib "github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
)

func TestApprovalsOnlyIncludesActionableSummaries(t *testing.T) {
	db, _ := fixture(t)
	now := time.Now().UTC()
	for _, row := range []any{
		&model.DatasetReview{ID: 1, DatasetID: 7, OwnerID: 2, Number: 2, Status: "pending", Name: "sample", CreatedAt: now, License: "private-text"},
		&model.DatasetReview{ID: 2, OwnerID: 2, Status: "publishing"},
		&lib.Review{ID: 1, OwnerID: 2, Name: "weights", Status: "failed", CreatedAt: now.Add(time.Minute)},
		&lib.Review{ID: 2, OwnerID: 2, Status: "published"},
		&transfer.Record{ID: 1, OwnerID: 2, Key: "upload", State: "pending", Summary: `{"name":"upload","sourcePath":"private-path","submitted":"2020-01-02T00:00:00Z"}`},
		&transfer.Record{ID: 2, OwnerID: 2, Key: "done", State: "done", Summary: "not read"},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	items, err := Approvals(t.Context())
	if err != nil || len(items) != 3 {
		t.Fatal(items, err)
	}
	if items[0].Kind != "transfer" || items[0].Name != "upload" || items[1].ResourceID != 7 ||
		items[1].Kind != "dataset" || items[1].Version != "v2" || items[1].Owner != "member" ||
		items[2].Kind != "model" || items[2].Status != "failed" {
		t.Fatalf("unexpected inbox order or fields: %+v", items)
	}
	raw, err := json.Marshal(items)
	if err != nil || strings.Contains(string(raw), "private-") {
		t.Fatalf("unexpected approval details: %s (%v)", raw, err)
	}
}
