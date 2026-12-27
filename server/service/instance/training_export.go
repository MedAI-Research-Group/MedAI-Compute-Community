package instance

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/experimentexport"
	"github.com/google/uuid"
)

func exportRuns(ctx context.Context, owner uint, ids []string) ([]model.TrainingRun, error) {
	if owner == 0 || len(ids) == 0 || len(ids) > 100 {
		return nil, errTraining
	}
	for _, id := range ids {
		u, err := uuid.Parse(id)
		if err != nil || u.String() != id {
			return nil, errTraining
		}
	}
	db := global.GVA_DB.WithContext(ctx)
	var user system.SysUser
	var runs []model.TrainingRun
	if db.First(&user, owner).Error != nil || !user.ComputeAccessEnabled() || user.ComputeRole != "member" ||
		ownedExperiments(db, user).Where("run IN ?", ids).Order("id DESC").Find(&runs).Error != nil || len(runs) != len(ids) {
		return nil, errTraining
	}
	for _, r := range runs {
		if r.DirectoryID == 0 {
			return nil, errTraining
		}
		scope, err := OpenWorkDirectory(ctx, r.DirectoryID, owner, false)
		if err != nil {
			return nil, errTraining
		}
		scope.Close()
	}
	return runs, nil
}

var sensitiveLabel = regexp.MustCompile(`(?i)(password|passwd|secret|token|bearer|api[ _-]?key|credential|private key|://|[?&][^=]+=|密码|密钥|令牌)`)

func exportLabel(name string) string {
	if sensitiveLabel.MatchString(name) {
		return "[redacted]"
	}
	return name
}

// Never include commands, arbitrary result messages, notification details,
// project paths, session IDs, account bindings or host/device identifiers.
func exportRecord(ctx context.Context, r model.TrainingRun, name string) (map[string]any, error) {
	best, err := TrainingBest(ctx, r.OwnerID, r.Run, nil)
	if err != nil {
		return nil, err
	}
	if best.Best != nil {
		best.Best.Source = exportLabel(best.Best.Source)
	}
	meta := r.Metadata
	meta.WorkspaceID, meta.DirectionID, meta.Direction = "", "", ""
	for i, d := range meta.Datasets {
		meta.Datasets[i].Reference = exportLabel(d.Reference)
		meta.Datasets[i].Version = exportLabel(d.Version)
	}
	for k := range meta.Parameters {
		switch k {
		case "learningRate", "batchSize", "epochs", "seed":
		default:
			delete(meta.Parameters, k)
		}
	}
	source := "manual"
	if r.Submission != nil {
		source = "submit"
	}
	record := map[string]any{
		"run": r.Run, "experiment": name, "experimentId": ExperimentID(r), "source": source,
		"createdAt": r.CreatedAt, "startedAt": r.StartedAt, "finishedAt": r.FinishedAt,
		"metadata": meta, "image": exportLabel(r.Image), "requestedCards": r.Cards, "estimatedMinutes": r.Minutes,
		"status": r.Status, "action": r.Action, "actionOutcome": trainingActionOutcome(r), "model": best,
		"units":   map[string]string{"cpu": "cores", "memory": "GiB", "model.time": "unix_ms", "model.size": "bytes"},
		"sources": map[string]string{"parameters": "member", "commit": "container Git", "image": "Docker", "model.value": "TensorBoard", "status": "Compute"},
	}
	if best.Best != nil {
		record["modelValueUnit"] = experimentexport.Unit(best.Best.Metric)
	}
	return record, nil
}

func exportSamples(ctx context.Context, c *experimentexport.CSV, r model.TrainingRun, name string) error {
	points, _, err := completeEvents(ctx, r)
	if err != nil {
		c.Warning(r.Run, name, err.Error())
	}
	for _, p := range points {
		c.Sample(r.Run, name, p.Metric, p.Split, strconv.FormatInt(p.Step, 10), "", p.Time, strconv.FormatFloat(p.Value, 'g', -1, 64))
	}
	if r.StartedAt == nil {
		return ctx.Err()
	}
	page := SeriesPage{GPU: make([][]MemorySample, len(r.LaunchDevices))}
	if err := page.readMemory(global.GVA_DB.WithContext(ctx), r); err != nil {
		return err
	}
	for i, card := range page.GPU {
		for _, p := range card {
			value := ""
			if p.Value != nil {
				value = strconv.FormatFloat(*p.Value, 'g', -1, 64)
			}
			c.Sample(r.Run, name, "gpu", "", "", strconv.Itoa(i+1), p.Time, value)
		}
	}
	for _, msg := range page.Warnings {
		c.Warning(r.Run, name, msg)
	}
	return ctx.Err()
}

type exportBuffer struct{ bytes.Buffer }

func (b *exportBuffer) Write(p []byte) (int, error) {
	if len(p) > 64<<20-b.Len() {
		return 0, errTraining
	}
	return b.Buffer.Write(p)
}

// TrainingExport renders a bounded snapshot without creating any files.
func TrainingExport(ctx context.Context, owner uint, ids []string, format string) ([]byte, error) {
	if format != "csv" && format != "json" {
		return nil, errTraining
	}
	runs, err := exportRuns(ctx, owner, ids)
	if err != nil {
		return nil, err
	}
	var buf exportBuffer
	var csv *experimentexport.CSV
	if format == "csv" {
		csv = experimentexport.NewCSV(&buf)
	}
	var records []map[string]any
	for _, r := range runs {
		name := exportLabel(strings.TrimSpace(r.Experiment))
		if name == "" {
			name = "手工登记"
		}
		if format == "csv" {
			if err := exportSamples(ctx, csv, r, name); err != nil {
				return nil, err
			}
			if err := csv.Finish(); err != nil {
				return nil, err
			}
		} else {
			record, err := exportRecord(ctx, r, name)
			if err != nil {
				return nil, err
			}
			records = append(records, record)
		}
	}
	if format == "json" {
		if err := json.NewEncoder(&buf).Encode(records); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), ctx.Err()
}

// Only send the exact rendered bytes after publishing under hard quota.
// Do not reopen the member-writable filename for the response.
func PublishTrainingExport(ctx context.Context, owner uint, ids []string, format string) (string, []byte, error) {
	data, err := TrainingExport(ctx, owner, ids, format)
	if err != nil {
		return "", nil, err
	}
	runs, err := exportRuns(ctx, owner, ids)
	if err != nil {
		return "", nil, err
	}
	scope, err := OpenWorkDirectory(ctx, runs[0].DirectoryID, owner, false)
	if err != nil {
		return "", nil, err
	}
	defer scope.Close()
	name := "medai-export-" + uuid.NewString() + "." + format
	store := checkpointStore{ctx, owner, scope}
	if err := store.Publish(name, func(w io.Writer) error { _, err := w.Write(data); return err }); err != nil {
		return "", nil, err
	}
	return name, data, nil
}
