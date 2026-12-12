// Command hdf-tracker-plane is the hdf tracker adapter for Plane (plane.so
// or a self-hosted Plane), protocol hdf-tracker/v1. The hdf CLI runs it once
// per call with a JSON request on stdin; the token comes in HDF_PLANE_TOKEN.
//
// Profile settings: workflow.tracker_host (default api.plane.so),
// workflow.tracker_project_id (the Plane project's id) and
// workflow.tracker_options: workspace (the workspace slug, required) and
// bots (comma-separated ids or emails of the agents' Plane accounts: their
// notes and their token count as a bot's).
package main

import (
	"context"
	"os"

	"github.com/Avanxo-Technology/hdf/cli/tracker"
)

func main() {
	os.Exit(tracker.Serve(context.Background(), os.Stdin, os.Stdout, func(c tracker.Config) (tracker.Tracker, error) {
		return newPlane(c, os.Getenv(tokenEnv))
	}))
}
