package instance

import (
	"slices"
	"testing"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	model "github.com/flipped-aurora/gin-vue-admin/server/model/instance"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestGPUChoiceAdmission(t *testing.T) {
	cards := []GPUCard{
		{UUID: "public", Index: 0, State: "available"},
		{UUID: "first", Index: 1, State: "available"},
		{UUID: "second", Index: 2, State: "available"},
	}
	owners := map[string]model.GPUOwnership{"public": {}, "first": {OwnerID: 9}, "second": {OwnerID: 9}}
	public, first, second := cards[0].choice(), cards[1].choice(), cards[2].choice()
	for _, tc := range []struct {
		name    string
		member  uint
		borrow  bool
		busy    bool
		count   int64
		choices []model.GPUChoice
		want    []string
	}{
		{"automatic", 1, true, false, 1, nil, []string{"public"}},
		{"choose second loan", 1, true, true, 1, []model.GPUChoice{second}, []string{"second"}},
		{"no consent", 1, false, true, 1, []model.GPUChoice{second}, nil},
		{"public first", 1, true, false, 1, []model.GPUChoice{second}, nil},
		{"mixed", 1, true, false, 2, []model.GPUChoice{public, second}, []string{"public", "second"}},
		{"busy with alternative", 1, true, true, 1, []model.GPUChoice{public}, nil},
		{"private pool", 9, false, false, 1, []model.GPUChoice{second}, []string{"second"}},
		{"contributor cannot select public", 9, true, false, 1, []model.GPUChoice{public}, nil},
		{"duplicate", 9, false, false, 2, []model.GPUChoice{first, first}, nil},
		{"wrong count", 9, false, false, 2, []model.GPUChoice{first}, nil},
		{"empty explicit selection", 1, true, false, 1, []model.GPUChoice{}, nil},
		{"reordered", 9, false, false, 1, []model.GPUChoice{{Index: 1, Key: second.Key}}, nil},
		{"cpu only", 1, false, false, 0, []model.GPUChoice{public}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := nodeResources{cards: slices.Clone(cards), owners: owners}
			if tc.busy {
				r.cards[0].State = "allocated"
			}
			ctx := WithGPUChoices(WithGPUBorrowing(t.Context(), tc.borrow), tc.choices)
			spec := instanceSpec{ResourceSpec: model.ResourceSpec{GpuCount: tc.count}}
			got, err := r.admitDevices(ctx, tc.member, spec, []string{"first"})
			if (err != nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestGPUChoiceReservations(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"))
	if err != nil {
		t.Fatal(err)
	}
	previous := global.GVA_DB
	global.GVA_DB = db
	t.Cleanup(func() { global.GVA_DB = previous })
	if err := db.AutoMigrate(&model.GPURequest{}); err != nil {
		t.Fatal(err)
	}
	cards := []GPUCard{{Index: 0, UUID: "A", State: "available"}, {Index: 1, UUID: "B", State: "available"}}
	start := time.Now().Add(time.Hour)
	end := start.Add(time.Hour)
	q := model.GPURequest{ID: 1, NodeID: 7, OwnerID: 2, GPUs: 1, GPUChoices: []model.GPUChoice{cards[1].choice()}, Extra: queueTarget(1)}
	for _, status := range []string{"queued", "held", "starting", "booked"} {
		q.Status = status
		if status == "booked" {
			q.StartsAt, q.EndsAt = &start, &end
		}
		if err := db.Save(&q).Error; err != nil {
			t.Fatal(err)
		}
		r := &nodeResources{cards: slices.Clone(cards)}
		if err := reserveQueue(t.Context(), map[int64]*nodeResources{7: r}, 0); err != nil {
			t.Fatal(err)
		}
		if r.cards[0].State != "available" || r.cards[1].State != "reserved" {
			t.Fatalf("%s reserved the wrong card: %+v", status, r.cards)
		}
	}
	if overlapsBooking(q, end, nil) || overlapsBooking(q, time.Now(), &start) || !overlapsBooking(q, start, &end) {
		t.Fatal("booking boundary must be half-open")
	}
	q2 := q
	q2.GPUChoices = []model.GPUChoice{cards[0].choice()}
	r := &nodeResources{cards: cards}
	if r.compete(q, q2) || !r.compete(q, q) {
		t.Fatal("independent choices should not compete")
	}
}

func TestGPUChoiceReservationWindows(t *testing.T) {
	cards := []GPUCard{
		{Index: 0, UUID: "A", State: "available"},
		{Index: 1, UUID: "B", State: "available"},
		{Index: 2, UUID: "C", State: "available"},
	}
	start := time.Now().Add(time.Hour)
	middle, end := start.Add(time.Hour), start.Add(2*time.Hour)
	rows := []model.GPURequest{
		{NodeID: 1, GPUs: 1, Status: "booked", StartsAt: &start, EndsAt: &middle, GPUChoices: []model.GPUChoice{cards[1].choice()}},
		{NodeID: 1, GPUs: 1, Status: "booked", StartsAt: &middle, EndsAt: &end, GPUChoices: []model.GPUChoice{cards[2].choice()}},
	}
	r := nodeResources{cards: slices.Clone(cards)}
	r.reserveBookings(rows, 1, start, nil, nil)
	if r.cards[0].State != "available" || r.cards[1].State != "reserved" || r.cards[2].State != "reserved" {
		t.Fatal("unbounded start must protect both devices", r.cards)
	}
	r.cards = slices.Clone(cards)
	r.reserveBookings(rows, 1, start, &middle, nil)
	if r.cards[1].State != "reserved" || r.cards[2].State != "available" {
		t.Fatal("adjacent booking should not prevent a bounded start", r.cards)
	}
	rows[0].GPUChoices = nil
	r.cards = slices.Clone(cards)
	r.reserveBookings(rows, 1, start, &middle, []model.GPUChoice{cards[0].choice()})
	if r.cards[0].State != "available" || r.cards[1].State != "reserved" {
		t.Fatal("automatic booking should leave the chosen card free", r.cards)
	}
}
