package dockershim

import (
	"testing"

	containerapi "github.com/moby/moby/api/types/container"
)

// images:in-use detection must not depend on English error strings alone.
// The delete path inspects the image and lists referencing containers; the
// matcher below decides which containers reference it.
func TestContainersUsingImage(t *testing.T) {
	items := []containerapi.Summary{
		{ID: "aaa111", ImageID: "sha256:img1", Image: "repo/app:1", Names: []string{"/web"}},
		{ID: "bbb222", ImageID: "sha256:img2", Image: "repo/app:2", Names: []string{"/db", "/db-alias"}},
		{ID: "ccc333", ImageID: "sha256:img1", Image: "repo/app:1"},
	}
	if got := containersUsingImage("repo/app:1", "sha256:img1", items); len(got) != 2 ||
		got[0] != "web" || got[1] != "ccc333" {
		t.Errorf("containersUsingImage = %v, want [web ccc333]", got)
	}
	if got := containersUsingImage("repo/app:3", "sha256:img3", items); len(got) != 0 {
		t.Errorf("unrelated image matched: %v", got)
	}
}
