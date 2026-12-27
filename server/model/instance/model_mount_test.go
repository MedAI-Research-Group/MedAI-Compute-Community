package instance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestPrivateModelContainerAccess(t *testing.T) {
	owner := int64(27)
	inst := instance.Instance{UserId: &owner, ModelMounts: []instance.DatasetMount{
		{Reference: "42", Visibility: instance.DatasetPublic, Source: "/host/library", Target: "/models/public/1/42"},
		{Reference: "43", Visibility: instance.DatasetPrivate, Source: "/host/private", Target: "/models/private/2/43"},
	}}
	if !inst.CanReadContainer(27, false) || inst.CanReadContainer(28, true) || inst.CanReadContainer(28, false) {
		t.Fatal("only the owner may read a container with private weights")
	}
	raw, err := json.Marshal(inst)
	if err != nil || strings.Contains(string(raw), "/host/") || strings.Contains(string(raw), "/models/") {
		t.Fatalf("raw instance exposed a model binding: %s (%v)", raw, err)
	}
	inst.ModelMounts = inst.ModelMounts[:1]
	if !inst.CanReadContainer(28, true) {
		t.Fatal("public-only model denied administrator access")
	}
}
