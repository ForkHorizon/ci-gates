// Tests the restart lock file.
package main

import (
	"testing"
	"time"
)

func TestFutureRestartStampDoesNotBlockForever(t *testing.T) {
	future := float64(time.Now().Add(365*24*time.Hour).UnixNano()) / 1e9
	if recentRestart(future, nil, time.Now()) {
		t.Fatal("a far-future stamp blocks restarts")
	}
	if !recentRestart(float64(time.Now().Add(10*time.Second).UnixNano())/1e9, nil, time.Now()) {
		t.Fatal("a stamp slightly ahead must still count as recent")
	}
}
