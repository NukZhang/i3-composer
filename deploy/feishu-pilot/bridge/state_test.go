package main

import (
	"errors"
	"fmt"
	"testing"
)

func TestDeliveryRetirementKeepsReplayKeysWithoutFillingQueue(t *testing.T) {
	s := state{}
	for i := range 850 {
		id := fmt.Sprintf("fixture-%d", i)
		if err := s.enqueue(id, "text", "synthetic"); err != nil {
			t.Fatal(err)
		}
		s.updateDelivery(id, "unknown", "")
		s.updateDelivery(id, "sent", "")
	}
	if err := s.enqueue("fixture-0", "text", "replay"); err != nil || len(s.Queue) != 0 {
		t.Fatal("retired delivery was requeued")
	}
	if err := s.enqueue("fixture-new", "text", "new"); err != nil || len(s.Queue) != 1 {
		t.Fatal("retired deliveries blocked the active queue")
	}
}

func TestPilotVolumeAllowsExactlyOneWriter(t *testing.T) {
	dir := t.TempDir()
	first, err := lockWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := lockWriter(dir); !errors.Is(err, errState) {
		if second != nil {
			second.Close()
		}
		t.Fatal("second volume writer was not refused")
	}
	first.Close()
	again, err := lockWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}
