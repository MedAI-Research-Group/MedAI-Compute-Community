package instance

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

func (inst Instance) CanReadContainer(userID uint, admin bool) bool {
	return (userID != 0 && inst.UserId != nil && *inst.UserId == int64(userID)) ||
		(admin && !inst.HasPrivateDatasets())
}
