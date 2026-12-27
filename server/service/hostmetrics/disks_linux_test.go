package hostmetrics

import "testing"

func TestAllocation(t *testing.T) {
	host := Disk{TotalBytes: 1000, UsedBytes: 600, AvailBytes: 350}
	volume := Disk{TotalBytes: 500, UsedBytes: 25, AvailBytes: 475}
	got := allocation(host, volume)
	if got == nil || got.ActualUsedBytes != 125 || got.ActualUsedPercent != 12.5 ||
		got.VolumeBytes != 500 || got.VolumeUsedBytes != 25 || got.VolumeAvailBytes != 475 {
		t.Fatalf("unexpected breakdown: %+v", got)
	}
	// Internal metadata and unavailable blocks remain counted as occupied.
	volume.AvailBytes = 470
	if got := allocation(host, volume); got == nil || got.ActualUsedBytes != 130 {
		t.Fatalf("reserved filesystem blocks were discounted: %+v", got)
	}
	volume.AvailBytes = 0
	if got := allocation(host, volume); got == nil || got.ActualUsedBytes != host.UsedBytes {
		t.Fatalf("full platform volume: %+v", got)
	}
	for _, invalid := range []Disk{
		{}, {TotalBytes: 601}, {TotalBytes: 500, UsedBytes: 501},
		{TotalBytes: 500, UsedBytes: 25, AvailBytes: 476},
		{TotalBytes: 500, Unavailable: "unreadable"},
	} {
		if got := allocation(host, invalid); got != nil {
			t.Errorf("expected raw host counters for %+v, got %+v", invalid, got)
		}
	}
}
