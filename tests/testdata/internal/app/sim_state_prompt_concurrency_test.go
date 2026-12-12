//go:build archive

package app

import (
	"fmt"
	"os"
	"sync"
	"testing"
)

func simPromptHome(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	promptSnapMu.Lock()
	promptSnap = promptSnapshot{}
	promptSnapMu.Unlock()
}

// TestSimPromptMemoisedRead: unchanged prompts.json is read once; a rename or
// a corrupt file is never served from the cache.
func TestSimPromptMemoisedRead(t *testing.T) {
	simPromptHome(t)
	if err := savePrompts([]Prompt{{Name: "a", Text: "one"}}); err != nil {
		t.Fatal(err)
	}
	base := promptFileReads.Load()
	if ps := loadPrompts(); len(ps) != 1 || ps[0].Name != "a" {
		t.Fatalf("loadPrompts = %+v", ps)
	}
	if got := promptFileReads.Load() - base; got != 1 {
		t.Fatalf("first load read the file %d times", got)
	}
	if ps := loadPrompts(); len(ps) != 1 || ps[0].Name != "a" {
		t.Fatalf("cached loadPrompts = %+v", ps)
	}
	if got := promptFileReads.Load() - base; got != 1 {
		t.Fatalf("unchanged prompts were reread %d times", got)
	}

	path, err := promptsPath()
	if err != nil {
		t.Fatal(err)
	}
	tmp := path + ".new"
	replace := func(data string) {
		t.Helper()
		if err := os.WriteFile(tmp, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}

	replace(`[{"name":"b","text":"two"}]`)
	if ps := loadPrompts(); len(ps) != 1 || ps[0].Name != "b" {
		t.Fatalf("external replacement not observed: %+v", ps)
	}

	replace(`{`)
	base = promptFileReads.Load()
	if ps := loadPrompts(); ps != nil {
		t.Fatalf("corrupt prompts = %+v, want nil", ps)
	}
	if ps := loadPrompts(); ps != nil {
		t.Fatalf("corrupt prompts second read = %+v, want nil", ps)
	}
	if got := promptFileReads.Load() - base; got != 2 {
		t.Fatalf("corrupt prompts cached: %d rereads, want 2", got)
	}
}

// TestSimPromptConcurrentWrites: concurrent add/remove/saveSystemPrompt keep
// every update. Without the read-modify-write lock, adds and removes are lost.
func TestSimPromptConcurrentWrites(t *testing.T) {
	simPromptHome(t)
	const adds = 19 // 19 initial + 12 replacements = 31, under maxPrompts=32
	const defaults = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, adds+defaults)

	for i := 0; i < adds; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if err := addPrompt(fmt.Sprintf("p%02d", i), "body"); err != nil {
				errs <- err
			}
		}(i)
	}
	for i := 0; i < defaults; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if err := saveSystemPrompt(fmt.Sprintf("default-%d", i)); err != nil {
				errs <- err
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("first phase: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}

	want := map[string]bool{"default": true}
	for i := 0; i < adds; i++ {
		want[fmt.Sprintf("p%02d", i)] = true
	}
	ps := loadPrompts()
	if len(ps) != len(want) {
		t.Fatalf("lost updates: %d prompts, want %d", len(ps), len(want))
	}
	for _, p := range ps {
		if !want[p.Name] {
			t.Fatalf("unexpected prompt %q", p.Name)
		}
		delete(want, p.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing prompts: %v", want)
	}

	const churn = 12
	var wg2 sync.WaitGroup
	start2 := make(chan struct{})
	errs2 := make(chan error, churn*2)
	for i := 0; i < churn; i++ {
		wg2.Add(1)
		go func(i int) {
			defer wg2.Done()
			<-start2
			if err := removePrompt(fmt.Sprintf("p%02d", i)); err != nil {
				errs2 <- err
			}
		}(i)
		wg2.Add(1)
		go func(i int) {
			defer wg2.Done()
			<-start2
			if err := addPrompt(fmt.Sprintf("r%02d", i), "replacement"); err != nil {
				errs2 <- err
			}
		}(i)
	}
	close(start2)
	wg2.Wait()
	close(errs2)
	for err := range errs2 {
		t.Errorf("second phase: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}

	want = map[string]bool{"default": true}
	for i := churn; i < adds; i++ {
		want[fmt.Sprintf("p%02d", i)] = true
	}
	for i := 0; i < churn; i++ {
		want[fmt.Sprintf("r%02d", i)] = true
	}
	ps = loadPrompts()
	if len(ps) != len(want) {
		t.Fatalf("lost updates: %d prompts, want %d", len(ps), len(want))
	}
	for _, p := range ps {
		if !want[p.Name] {
			t.Fatalf("unexpected prompt %q", p.Name)
		}
		delete(want, p.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing prompts: %v", want)
	}
}
