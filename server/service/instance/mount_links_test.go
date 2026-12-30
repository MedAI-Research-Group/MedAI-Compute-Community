package instance

import (
	"testing"

	"github.com/moby/moby/api/types/container"
)

func TestResourceLinks(t *testing.T) {
	mounts := []container.MountPoint{
		{Type: "bind", Source: "/workspace", Destination: "/data", RW: true},
		{Type: "bind", Source: "/library", Destination: "/models/private/1/2", RW: true},
		{Type: "volume", Source: "/library", Destination: "/datasets/public/a"},
		{Type: "bind", Source: "/library", Destination: "/datasets/../other"},
		{Type: "bind", Source: "/library", Destination: "/models-old/a"},
	}
	if links := resourceLinks(mounts); links.Datasets || links.Models {
		t.Fatal(links)
	}
	for _, target := range []string{"/datasets/legacy", "/datasets/public/a", "/datasets/private/1/v1"} {
		links := resourceLinks(append(mounts, container.MountPoint{Type: "bind", Source: "/library", Destination: target}))
		if !links.Datasets || links.Models {
			t.Fatal(target, links)
		}
	}
	mounts[1].RW = false
	if links := resourceLinks(mounts); links.Datasets || !links.Models {
		t.Fatal(links)
	}
}
