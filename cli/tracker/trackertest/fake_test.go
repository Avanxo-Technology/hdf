package trackertest

import (
	"testing"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

func TestFakeKeepsTheContract(t *testing.T) {
	Contract(t, Fixture{
		Tracker: NewFake(tracker.Task{ID: "7", Ticket: "ABC-1", Title: "A task", Status: "todo"}),
		Ticket:  "ABC-1", MoveTo: "doing", Unknown: "ABC-999",
	})
}
