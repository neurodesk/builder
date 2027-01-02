package ir

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	bkclient "github.com/moby/buildkit/client"
	digest "github.com/opencontainers/go-digest"
)

func TestStreamSolveStatusConcurrentVertexNamesNoRace(t *testing.T) {
	ctx := context.Background()
	statusCh := make(chan *bkclient.SolveStatus, 32)
	outCh := make(chan Event, 32)

	initialDigest := digest.FromString("initial-vertex")
	vertexNames := map[string]string{
		initialDigest.String(): "custom-initial-name",
	}
	var mu sync.Mutex

	var producerWG sync.WaitGroup
	producerWG.Add(1)
	go func() {
		defer producerWG.Done()
		streamSolveStatus(ctx, statusCh, vertexNames, &mu, outCh, nil)
		close(outCh)
	}()

	const totalUpdates = 200
	var consumerWG sync.WaitGroup
	consumerWG.Add(1)
	var firstSnapshotLen int
	var lastSnapshotLen int
	var firstEvent Event
	gotFirst := false

	go func() {
		defer consumerWG.Done()
		for ev := range outCh {
			// Concurrently marshal and iterate ev.VertexNames while the producer
			// continues updating vertexNames for subsequent status events.
			if _, err := json.Marshal(ev); err != nil {
				t.Errorf("marshal event: %v", err)
			}
			for k, v := range ev.VertexNames {
				if k == "" || v == "" {
					t.Errorf("unexpected empty key/value in VertexNames: %q=%q", k, v)
				}
			}
			if !gotFirst {
				gotFirst = true
				firstEvent = ev
				firstSnapshotLen = len(ev.VertexNames)
			}
			lastSnapshotLen = len(ev.VertexNames)
		}
	}()

	// First status uses pre-populated custom name when Vertex.Name is empty.
	statusCh <- &bkclient.SolveStatus{
		Vertexes: []*bkclient.Vertex{
			{Digest: initialDigest, Name: ""},
		},
	}

	for i := 0; i < totalUpdates; i++ {
		d := digest.FromString(fmt.Sprintf("vertex-%d", i))
		statusCh <- &bkclient.SolveStatus{
			Vertexes: []*bkclient.Vertex{
				{Digest: d, Name: fmt.Sprintf("step-%d", i)},
			},
		}
	}
	close(statusCh)

	producerWG.Wait()
	consumerWG.Wait()

	if firstSnapshotLen != 1 {
		t.Fatalf("expected first event snapshot to stay immutable with len 1, got %d", firstSnapshotLen)
	}
	if len(firstEvent.VertexNames) != 1 {
		t.Fatalf("first event VertexNames was mutated after emission: len=%d", len(firstEvent.VertexNames))
	}
	if firstEvent.Status.Vertexes[0].Name != "custom-initial-name" {
		t.Fatalf("expected pre-populated vertex name, got %q", firstEvent.Status.Vertexes[0].Name)
	}
	if lastSnapshotLen != totalUpdates+1 {
		t.Fatalf("expected final snapshot len %d, got %d", totalUpdates+1, lastSnapshotLen)
	}
}

func TestStreamSolveStatusStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	statusCh := make(chan *bkclient.SolveStatus, 4)
	// Unbuffered output channel with no reader: must unblock when ctx is cancelled.
	outCh := make(chan Event)

	vertexNames := map[string]string{}
	var mu sync.Mutex

	done := make(chan struct{})
	go func() {
		defer close(done)
		streamSolveStatus(ctx, statusCh, vertexNames, &mu, outCh, nil)
	}()

	statusCh <- &bkclient.SolveStatus{
		Vertexes: []*bkclient.Vertex{
			{Digest: digest.FromString("v1"), Name: "step-1"},
		},
	}
	cancel()
	close(statusCh)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("streamSolveStatus deadlocked after context cancellation")
	}
}

func TestEmitFinalEventOnCancelledContextNoDeadlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outCh := make(chan Event) // unbuffered, no reader

	done := make(chan struct{})
	go func() {
		defer close(done)
		emitFinalEvent(ctx, outCh, nil, Event{Type: EventTypeError, Error: "cancelled"})
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emitFinalEvent blocked on cancelled context")
	}
}
