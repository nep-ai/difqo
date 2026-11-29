package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nep-ai/difqo/internal/store"
)

func TestIndependentReviewRejectsUnverifiedAndBinaryPatch(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "attempt-5-123")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	patch := []byte("diff --git a/logo b/logo\nGIT binary patch\nliteral 0\n")
	if err := os.WriteFile(filepath.Join(dir, "change.diff"), patch, 0o600); err != nil {
		t.Fatal(err)
	}
	candidate := strings.Repeat("a", 40)
	snapshot := &store.Snapshot{Candidate: candidate, PatchSHA256: strings.Repeat("b", 64)}
	task := store.Task{
		ChiefReview: &store.ChiefReview{Candidate: candidate},
		Attempt:     &store.Attempt{ID: 5, Result: &store.Result{Artifacts: "attempt-5-123", Snapshot: snapshot}},
	}
	options := Options{ArtifactRoot: root}
	if _, _, err := options.ReviewChiefPatch(context.Background(), task); err == nil {
		t.Fatal("digest mismatch reached the reviewer")
	}
	snapshot.PatchSHA256 = patchDigest(patch)
	state, reason, err := options.ReviewChiefPatch(t.Context(), task)
	if err != nil || state != "attention" || !strings.Contains(reason, "binary") {
		t.Fatalf("unexpected binary review result: %s %s %v", state, reason, err)
	}
	task.Attempt.Result.Artifacts = "123"
	if _, _, err := options.ReviewChiefPatch(t.Context(), task); err == nil {
		t.Fatal("artifact without its attempt prefix was accepted")
	}
}
