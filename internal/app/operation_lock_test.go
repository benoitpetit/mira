package app

import (
	"testing"
	"time"
)

func TestBeginOperationBlocksExclusiveMaintenance(t *testing.T) {
	application := &Application{}
	release := application.BeginOperation()
	attempting := make(chan struct{})
	acquired := make(chan struct{})
	go func() {
		close(attempting)
		application.operationMu.Lock()
		close(acquired)
		application.operationMu.Unlock()
	}()
	<-attempting
	select {
	case <-acquired:
		t.Fatal("exclusive maintenance started while an operation was active")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("exclusive maintenance stayed blocked after operation completed")
	}
}

func TestBeginOperationWaitsForExclusiveMaintenance(t *testing.T) {
	application := &Application{}
	application.operationMu.Lock()
	attempting := make(chan struct{})
	started := make(chan struct{})
	go func() {
		close(attempting)
		release := application.BeginOperation()
		close(started)
		release()
	}()
	<-attempting
	select {
	case <-started:
		application.operationMu.Unlock()
		t.Fatal("normal operation started during exclusive maintenance")
	case <-time.After(20 * time.Millisecond):
	}
	application.operationMu.Unlock()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("normal operation stayed blocked after maintenance completed")
	}
}
