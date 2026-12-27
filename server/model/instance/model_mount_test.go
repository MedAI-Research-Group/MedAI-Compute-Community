package instance_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/flipped-aurora/gin-vue-admin/server/model/instance"
)

func TestModelVersionID(t *testing.T) {
	if id, ok := instance.ModelVersionID("42"); !ok || id != 42 {
		t.Fatalf("canonical model version = %d, %v", id, ok)
	}
	for _, ref := range []string{"", "0", "042", "-1", "+1", " 1", "public:@v/42", "18446744073709551616"} {
		if _, ok := instance.ModelVersionID(ref); ok {
			t.Errorf("accepted invalid model version %q", ref)
		}
	}
}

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
