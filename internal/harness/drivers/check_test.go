package drivers

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
)

func TestCheck(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing installed; not parallel for that reason
	for _, id := range IDs {
		s, err := Check(t.Context(), id, harness.Program{}, harness.NewProcesses(t.TempDir()))
		if err != nil || s.State != NotInstalled || !strings.Contains(s.Detail, harness.DisplayName(id)) || s.Models == nil {
			t.Errorf("%s without a program: %+v, %v", id, s, err)
		}
	}
	if _, err := Check(t.Context(), "other", harness.Program{}, harness.NewProcesses("")); err == nil {
		t.Error("an unknown harness was checked")
	}
}

func TestCheckReportsLoginVersionAndModels(t *testing.T) {
	each(t, func(t *testing.T, id string, _ harness.Driver, f *harnesstest.Fake) {
		dir := t.TempDir()
		check := func() Status {
			t.Helper()
			s, err := Check(t.Context(), id, harness.Program{Path: f.Path}, harness.NewProcesses(dir))
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		s := check()
		if s.State != Ready || s.Version != "9.8.7" || s.Path != f.Path || len(s.Models) != 1 {
			t.Fatalf("status = %+v", s)
		}
		want := harness.Model{ID: "big", Name: "Big", Description: "For work", Efforts: []string{"low", "high"}}
		if id == harness.Pi {
			want.ID = "For work/big"
		}
		if Experimental(id) {
			if s.Models[0].Efforts != nil {
				t.Fatal("probed unselected ACP model")
			}
			var err error
			s, err = CheckModel(t.Context(), id, harness.Program{Path: f.Path}, harness.NewProcesses(dir), dir, "big")
			if err != nil || len(s.Models) != 1 {
				t.Fatalf("targeted check: %+v %v", s, err)
			}
		}
		want.Current = Experimental(id)
		if !reflect.DeepEqual(s.Models[0], want) {
			t.Errorf("model = %+v, want %+v", s.Models[0], want)
		}
		if files, _ := os.ReadDir(dir); len(files) != 0 {
			t.Errorf("the check left %v behind", files)
		}

		f.Pretend(t, "loggedout")
		if s := check(); s.State != NotSignedIn || !strings.Contains(s.Command, traits[id].login) || len(s.Models) != 0 {
			t.Errorf("logged out: %+v", s)
		}
		f.Pretend(t, "old")
		if s := check(); s.State != Failed || !strings.Contains(s.Detail, traits[id].update) {
			t.Errorf("old version: %+v", s)
		}
	})
}

func TestACPOptionsWithoutSession(t *testing.T) {
	f := harnesstest.New(t, harness.OpenCode)
	f.Pretend(t, "options")
	status, err := Check(t.Context(), harness.OpenCode, harness.Program{Path: f.Path}, harness.NewProcesses(t.TempDir()))
	if err != nil || status.State != Ready || len(status.Models) != 1 || !status.Models[0].Current || len(status.Models[0].Efforts) != 2 {
		t.Fatalf("options: %+v %v", status, err)
	}
}
