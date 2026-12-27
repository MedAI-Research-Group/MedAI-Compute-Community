package instance

import (
	"context"
	"errors"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

type handoffEngine struct {
	candidate                   types.ContainerJSON
	inspected, stopped, removed int
	missingSource               bool
}

func (f *handoffEngine) ContainerInspect(_ context.Context, id string) (types.ContainerJSON, error) {
	f.inspected++
	if id == "source" && !f.missingSource {
		return types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: id, State: &types.ContainerState{Status: "exited"}, HostConfig: &container.HostConfig{}}}, nil
	}
	if id == f.candidate.ID || "/"+id == f.candidate.Name {
		return f.candidate, nil
	}
	return types.ContainerJSON{}, errors.New("unexpected container")
}
func (f *handoffEngine) ContainerStop(_ context.Context, id string, _ container.StopOptions) error {
	if id != f.candidate.ID {
		return errors.New("wrong stop")
	}
	f.stopped++
	f.candidate.State = &types.ContainerState{Status: "exited"}
	return nil
}
func (f *handoffEngine) ContainerRemove(_ context.Context, id string, opts container.RemoveOptions) error {
	if id != f.candidate.ID || opts.Force {
		return errors.New("unsafe remove")
	}
	f.removed++
	return nil
}

func handoffFixture(t *testing.T) (model.Instance, model.SwitchHandoff, *handoffEngine) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	saved := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = saved; conn.Close() })
	if err = db.AutoMigrate(&model.Instance{}, &model.SwitchHandoff{}, &model.GPUAllocation{}); err != nil {
		t.Fatal(err)
	}
	j := model.SwitchHandoff{SourceID: "source", UserID: 2, NodeID: 3, WorkDirectoryID: 4, CandidateName: "switch-attempt"}
	source := model.Instance{ContainerId: &j.SourceID, UserId: &j.UserID, NodeId: &j.NodeID, WorkDirectoryID: &j.WorkDirectoryID, ContainerStatus: ptr("exited"), ProvisionedSpec: &model.ResourceSpec{CpuCores: 4}}
	if err = db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	j.InstanceID = source.ID
	if err = db.Create(&j).Error; err != nil {
		t.Fatal(err)
	}
	fake := &handoffEngine{candidate: types.ContainerJSON{ContainerJSONBase: &types.ContainerJSONBase{ID: "candidate", Name: "/" + j.CandidateName, State: &types.ContainerState{Status: "created"}, HostConfig: &container.HostConfig{}}, Config: &container.Config{Labels: map[string]string{"medai.switch.previous": j.SourceID}}}}
	return source, j, fake
}

func TestSwitchCrashBeforeIDRecorded(t *testing.T) {
	_, j, f := handoffFixture(t)
	ctx := context.Background()
	f.missingSource = true
	if recoverSwitch(ctx, f, j) == nil || f.removed != 0 {
		t.Fatal("discarded the only surviving layer")
	}
	f.missingSource = false
	if err := recoverSwitch(ctx, f, j); err != nil || f.removed != 1 {
		t.Fatal("did not recover by unique name", err)
	}
	if err := RecoverSwitches(ctx); err != nil {
		t.Fatal(err)
	}
	if recoverSwitch(ctx, f, j) == nil || f.removed != 1 {
		t.Fatal("replayed cleared journal")
	}
}

func TestSwitchUncertainStartRetainsBoth(t *testing.T) {
	for _, status := range []string{"created", "running", "exited"} {
		t.Run(status, func(t *testing.T) {
			_, j, f := handoffFixture(t)
			ctx := context.Background()
			if err := advanceSwitch(ctx, &j, f.candidate.ID, false); err != nil {
				t.Fatal(err)
			}
			if err := advanceSwitch(ctx, &j, f.candidate.ID, true); err != nil {
				t.Fatal(err)
			}
			f.candidate.State = &types.ContainerState{Status: status, Running: status == "running"}
			for i := 0; i < 2; i++ {
				var persisted model.SwitchHandoff
				if err := global.GVA_DB.First(&persisted, j.InstanceID).Error; err != nil {
					t.Fatal(err)
				}
				if !errors.Is(recoverSwitch(ctx, f, persisted), errSwitchRecovery) || f.removed != 0 || f.candidate.State.Running {
					t.Fatal("unsafe recovery")
				}
			}
			var source model.Instance
			if err := global.GVA_DB.First(&source, j.InstanceID).Error; err != nil || value(source.ContainerId) != j.SourceID || source.ProvisionedSpec.CpuCores != 4 {
				t.Fatal("lost source", err)
			}
			if status == "running" && f.stopped != 1 {
				t.Fatal("did not stop exactly once")
			}
		})
	}
}

func TestSwitchCommitAtomicAndNoReplay(t *testing.T) {
	next, j, f := handoffFixture(t)
	ctx := context.Background()
	if err := advanceSwitch(ctx, &j, f.candidate.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := advanceSwitch(ctx, &j, f.candidate.ID, true); err != nil {
		t.Fatal(err)
	}
	next.ContainerId = &j.CandidateID
	next.ContainerStatus = ptr("running")
	next.GPUDeviceIDs = []string{""}
	if commitSwitch(ctx, j, &next) == nil {
		t.Fatal("invalid ledger committed")
	}
	var source model.Instance
	if global.GVA_DB.First(&source, j.InstanceID).Error != nil || value(source.ContainerId) != j.SourceID {
		t.Fatal("partial publication")
	}
	next.GPUDeviceIDs = []string{"GPU-1"}
	if err := commitSwitch(ctx, j, &next); err != nil {
		t.Fatal(err)
	}
	if err := RecoverSwitches(ctx); err != nil {
		t.Fatal(err)
	}
	if recoverSwitch(ctx, f, j) == nil || f.inspected != 0 {
		t.Fatal("replayed a completed handoff")
	}
	var published model.Instance
	if global.GVA_DB.First(&published, j.InstanceID).Error != nil || value(published.ContainerId) != j.CandidateID {
		t.Fatal("lost verified candidate")
	}
}

func TestSwitchStaleSourceFailsClosed(t *testing.T) {
	source, j, f := handoffFixture(t)
	if err := global.GVA_DB.Model(&source).Update("container_id", "other").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if advanceSwitch(ctx, &j, f.candidate.ID, false) == nil || recoverSwitch(ctx, f, j) == nil || f.inspected != 0 {
		t.Fatal("acted on unrelated binding")
	}
}
