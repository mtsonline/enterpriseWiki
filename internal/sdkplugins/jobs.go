package sdkplugins

import (
	"context"
	"fmt"
	"regexp"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Jobs of SDK plugins (manifest: jobs): timed tasks the host starts with
// Plugin.RunJob. The schedule, the claim of a run in a cluster, the time
// limit and the history are the application's (internal/app/sdkjobs.go);
// here the manifest is checked and the plugin is called.

var jobNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

// maxJobs bounds the jobs of one plugin.
const maxJobs = 20

// checkJobs: names of lower-case letters, digits, - and _, each once, an
// interval and a time limit; the host raises a shorter interval to the
// limit core.plugins.job_min_seconds and cuts a longer run at
// core.plugins.sdk_job_seconds when it runs the job.
func checkJobs(mf *pluginv1.Manifest) error {
	jobs := mf.GetJobs()
	if len(jobs) > maxJobs {
		return fmt.Errorf("jobs: at most %d", maxJobs)
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		name := j.GetName()
		switch {
		case !jobNameRe.MatchString(name):
			return fmt.Errorf("job %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case seen[name]:
			return fmt.Errorf("job %s is listed twice", name)
		case j.GetIntervalSeconds() <= 0:
			return fmt.Errorf("job %s: interval_seconds is required", name)
		case j.GetTimeoutSeconds() <= 0:
			return fmt.Errorf("job %s: timeout_seconds is required", name)
		}
		seen[name] = true
	}
	return nil
}

// Job is a job of a usable SDK plugin.
type Job struct {
	Plugin string
	Def    *pluginv1.Job
}

// Jobs are the jobs of the plugins that are usable (configured, with a
// valid manifest), running or not: the scheduler starts a plugin that is
// due.
func (m *Manager) Jobs() []Job {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil {
			continue
		}
		for _, j := range e.manifest.GetJobs() {
			out = append(out, Job{Plugin: e.info.ID, Def: j})
		}
	}
	return out
}

// Job returns the job name of the usable plugin pluginID.
func (m *Manager) Job(pluginID, name string) (Job, bool) {
	for _, j := range m.Jobs() {
		if j.Plugin == pluginID && j.Def.GetName() == name {
			return j, true
		}
	}
	return Job{}, false
}

// RunJob asks the plugin to run one of its jobs, starting the plugin if
// needed; the caller sets the deadline.
func (m *Manager) RunJob(ctx context.Context, pluginID string, req *pluginv1.RunJobRequest) (*pluginv1.RunJobResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.RunJob(ctx, req)
}
