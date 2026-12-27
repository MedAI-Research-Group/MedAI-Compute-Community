package integration

import (
	"os"
	"path/filepath"
	"testing"

	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/modellibrary"
)

func TestLibraryUsageByResourceAndScope(t *testing.T) {
	f := newFileFixture(t)
	login := f.memberLogin(t)
	owner, member := login(1)
	_, other := login(2)
	root := t.TempDir()
	t.Setenv("EVAL_DATASETS_ROOT", root)
	t.Setenv("MEDAI_PROJECT_QUOTA", "0")
	const registered = "original-study"
	const diskBytes = 1 << 25
	if err := os.MkdirAll(filepath.Join(root, collectionDirectory, "public", registered), 0700); err != nil {
		t.Fatal(err)
	}

	// Only the registered public directory occupies disk in this fixture.
	// Logical version sizes must not replace the shared filesystem measurement.
	for _, rows := range []any{
		&[]model.StorageLimit{{Kind: "private", LimitGiB: 2}, {Kind: "public", LimitGiB: 3}},
		&[]modellibrary.Model{
			{ID: 1, Visibility: "private", OwnerID: owner, Name: "weights"},
			{ID: 2, Visibility: "public", Name: "weights"},
		},
		&[]modellibrary.Version{
			{ID: 1, ModelID: 1, Version: "1", TaskKey: "first", Size: 11},
			{ID: 2, ModelID: 1, Version: "2", TaskKey: "second", Size: 17},
			{ID: 3, ModelID: 1, Version: "3", TaskKey: "removed", Size: 101},
			{ID: 4, ModelID: 2, Version: "1", TaskKey: "published", Size: 29},
		},
		&[]model.Dataset{
			{ID: 1, Visibility: model.DatasetPrivate, OwnerID: owner, Name: "study", LastNumber: 3},
			{ID: 2, Visibility: model.DatasetPublic, Name: "study", LastNumber: 1},
		},
		&[]model.DatasetVersion{
			{ID: 1, DatasetID: 1, Visibility: model.DatasetPrivate, OwnerID: owner, Number: 1, Size: 31},
			{ID: 2, DatasetID: 1, Visibility: model.DatasetPrivate, OwnerID: owner, Number: 2, Size: 37},
			{ID: 3, DatasetID: 1, Visibility: model.DatasetPrivate, OwnerID: owner, Number: 3, Size: 103},
			{ID: 4, DatasetID: 2, Visibility: model.DatasetPublic, Number: 1, Size: 43, InPlacePath: registered, InPlaceDiskBytes: diskBytes},
		},
	} {
		if err := f.db.Create(rows).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, version := range []any{&modellibrary.Version{}, &model.DatasetVersion{}} {
		if err := f.db.Delete(version, 3).Error; err != nil {
			t.Fatal(err)
		}
	}

	type quota struct {
		ModelUsed   *uint64 `json:"modelUsed"`
		DatasetUsed *uint64 `json:"datasetUsed"`
		Used        uint64  `json:"used"`
		Limit       uint64  `json:"limit"`
		Total       uint64  `json:"total"`
	}
	check := func(token, scope string, models, datasets, limit uint64) {
		t.Helper()
		var byScope map[string]quota
		expectFileResponse(t, f.call("GET", "/models/quota", token, "", nil, nil), 0, &byScope)
		var library struct{ Quota quota }
		expectFileResponse(t, f.call("GET", "/instance/datasetLibrary?visibility="+scope, token, "", nil, nil), 0, &library)
		mq, dq := byScope[scope], library.Quota
		for endpoint, q := range map[string]quota{"models": mq, "datasets": dq} {
			if q.ModelUsed == nil || q.DatasetUsed == nil {
				t.Fatalf("%s %s missing resource usage", scope, endpoint)
			}
			if *q.ModelUsed != models || *q.DatasetUsed != datasets {
				t.Errorf("%s %s model/dataset bytes = %d/%d, want %d/%d", scope, endpoint, *q.ModelUsed, *q.DatasetUsed, models, datasets)
			}
		}
		if mq.Limit != limit || dq.Total != limit || mq.Used != dq.Used ||
			(scope == "public" && mq.Used < diskBytes) || (scope == "private" && mq.Used != 0) {
			t.Errorf("%s shared used/limit = %d/%d for models, %d/%d for datasets", scope, mq.Used, mq.Limit, dq.Used, dq.Total)
		}
	}
	check(member, "private", 11+17, 31+37, 2<<30)
	check(other, "private", 0, 0, 2<<30)
	check(other, "public", 29, 43, 3<<30)
}
