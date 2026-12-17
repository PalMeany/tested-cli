package disk

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/PalMeany/tested-cli/internal/cleanup"
)

func TestChooseSize(t *testing.T) {
	if s, _ := ChooseSize(256*mib, 0, 100<<30); s != 256*mib {
		t.Fatalf("plain %d", s)
	}
	// adaptive: 4 GiB RAM -> 5 GiB file
	if s, _ := ChooseSize(256*mib, 4<<30, 100<<30); s != 5<<30 {
		t.Fatalf("adaptive %d", s)
	}
	// free space caps the file at 40%
	if s, note := ChooseSize(1<<30, 0, 10<<30); s != 4<<30/mib*mib/4 || note != "" {
		t.Fatalf("fits %d %q", s, note)
	}
	if s, note := ChooseSize(1<<30, 0, 2<<30); s > (2<<30)*4/10 || note == "" {
		t.Fatalf("over 40%%: %d %q", s, note)
	}
	if s, note := ChooseSize(1<<30, 0, 1<<30); s != 0 || note == "" {
		t.Fatalf("no space: %d %q", s, note)
	}
}

func TestAlignedBuf(t *testing.T) {
	b := alignedBuf(8192, 1)
	if len(b) != 8192 || uintptr(unsafe.Pointer(&b[0]))%align != 0 {
		t.Fatal("not aligned")
	}
}

func TestRunRemovesFile(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	dir := t.TempDir()
	r := Run(context.Background(), Options{Dir: dir, TargetBytes: 64 * mib, WriteCap: 5 * time.Second, PhaseDur: 150 * time.Millisecond})
	if r.Error != "" {
		t.Skipf("disk test unavailable here: %s", r.Error)
	}
	if r.SeqWrite == nil || r.RandRead == nil || r.RandRead.IOPS <= 0 || r.RandWrite.IOPS <= 0 {
		t.Fatalf("%+v", r)
	}
	if r.Engine == "" || r.QD != QDRand || r.RandRead.QD != QDRand || r.SeqWrite.QD != QDSeq || r.RandRead.Engine == "" {
		t.Fatalf("engine/qd not reported: %q %d %+v", r.Engine, r.QD, r.RandRead)
	}
	if runtime.GOOS != "linux" && r.Engine != EngineSync {
		t.Fatalf("non-linux engine %q", r.Engine)
	}
	m, _ := filepath.Glob(filepath.Join(dir, ".tested-*"))
	if len(m) != 0 || cleanup.Pending() != 0 {
		t.Fatalf("leftover %v", m)
	}
	_ = os.Remove
}

func TestRunSyncEngine(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	t.Setenv("TESTED_DISK_ENGINE", "sync")
	r := Run(context.Background(), Options{Dir: t.TempDir(), TargetBytes: 64 * mib, WriteCap: 5 * time.Second, PhaseDur: 100 * time.Millisecond})
	if r.Error != "" {
		t.Skipf("disk test unavailable here: %s", r.Error)
	}
	if r.Engine != EngineSync || r.RandWrite.Engine != EngineSync || r.RandWrite.Workers != QDRand || r.RandWrite.IOPS <= 0 {
		t.Fatalf("%q %+v", r.Engine, r.RandWrite)
	}
}
