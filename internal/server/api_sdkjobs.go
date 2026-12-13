package server

import (
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// routesSDKJobs registers the jobs of SDK plugins (manifest: jobs): their
// schedule with the latest runs, and starting a job by hand where its
// manifest allows it. Instance administrators only, like the rest of the
// SDK plugins.
func (s *Server) routesSDKJobs() {
	// action: core.plugins.sdk.jobs.list (the jobs of an SDK plugin with their latest runs)
	s.handle("GET /api/v1/admin/plugins/sdk/{id}/jobs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		return s.app.SDKJobs(r.Context(), id)
	})
	// action: core.plugins.sdk.jobs.run (a job of an SDK plugin started by hand; wait=true returns when it ended)
	s.handle("POST /api/v1/admin/plugins/sdk/{id}/jobs/{job}/run", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireInstance(r); err != nil {
			return nil, err
		}
		var in struct {
			DryRun bool `json:"dry_run"`
			Wait   bool `json:"wait"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		id, err := s.sdkPluginID(r)
		if err != nil {
			return nil, err
		}
		job := r.PathValue("job")
		run, err := s.app.RunSDKJob(r.Context(), identity.From(r.Context()), id, job, in.DryRun, in.Wait)
		if err != nil {
			return nil, err
		}
		if err := audit.Log(r.Context(), s.app.DB, "plugin.job.run", "plugin", 0, nil, map[string]any{"plugin": id, "job": job, "run": run, "dry_run": in.DryRun}); err != nil {
			return nil, err
		}
		if in.Wait {
			jobs, err := s.app.SDKJobs(r.Context(), id)
			if err != nil {
				return nil, err
			}
			for _, j := range jobs {
				for _, x := range j.Runs {
					if x.ID == run {
						return x, nil
					}
				}
			}
			return nil, apperr.NotFound("run")
		}
		return map[string]int64{"run": run}, nil
	})
}
