package instance

import (
	"fmt"
	"strconv"
	"strings"
)

func (v DatasetVersion) Reference() string {
	return fmt.Sprintf("%s:@v/%d", v.Visibility, v.ID)
}

func (v DatasetVersion) Target() string {
	return fmt.Sprintf("/datasets/%s/%d/v%d", v.Visibility, v.DatasetID, v.Number)
}

type DatasetVisibility string

const (
	DatasetLegacy  DatasetVisibility = ""
	DatasetPublic  DatasetVisibility = "public"
	DatasetPrivate DatasetVisibility = "private"
)

// DatasetMount records the validated binding, including its original host path.
// Rows created before dataset visibility was introduced keep their original relative paths.
type DatasetMount struct {
	Reference  string
	Visibility DatasetVisibility
	Source     string
	Target     string
	// Omit empty versions to preserve the authenticated JSON of queued legacy jobs.
	Version string `json:",omitempty"`
}

// DatasetVersionID accepts only canonical references, including for audit targets.
func DatasetVersionID(reference string) (uint, bool) {
	scope, number, found := strings.Cut(reference, ":@v/")
	if !found || (scope != string(DatasetPublic) && scope != string(DatasetPrivate)) {
		return 0, false
	}
	return decimalVersionID(number)
}

// ModelVersionID parses the bare decimal reference stored for a model mount.
func ModelVersionID(reference string) (uint, bool) {
	return decimalVersionID(reference)
}

func decimalVersionID(number string) (uint, bool) {
	id, err := strconv.ParseUint(number, 10, strconv.IntSize)
	return uint(id), err == nil && id != 0 && number == strconv.FormatUint(id, 10)
}

func (inst Instance) HasPrivateDatasets() bool {
	for _, mount := range inst.DatasetMounts {
		if mount.Visibility == DatasetPrivate {
			return true
		}
	}
	return false
}

func (inst Instance) HasScopedDatasets() bool {
	for _, mount := range inst.DatasetMounts {
		if mount.Visibility == DatasetPublic || mount.Visibility == DatasetPrivate {
			return true
		}
	}
	return false
}

func (inst Instance) HasPrivateModels() bool {
	for _, mount := range inst.ModelMounts {
		if mount.Visibility != DatasetPublic {
			return true
		}
	}
	return false
}

func (inst Instance) CanReadContainer(userID uint, admin bool) bool {
	return (userID != 0 && inst.UserId != nil && *inst.UserId == int64(userID)) ||
		(admin && !inst.HasPrivateDatasets() && !inst.HasPrivateModels())
}
