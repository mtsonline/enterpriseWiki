package app

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Jobs of SDK plugins (manifest: jobs). The server checks every few
// seconds which jobs are due and starts each with Plugin.RunJob, a job
// with per_site once for every open site, any other once for the site
// "main". A run is claimed by a row in sdk_job_runs (shared schema): its
// unique index on the running runs lets only one node of a cluster start
// a job for a site, and no connection is held while it runs. The history
// of the runs is the same table; the newest sdkJobsKeep runs of each job
// and site are kept.

const (
	// sdkJobsTick is how often the server looks for due jobs.
	sdkJobsTick = 5 * time.Second
	// sdkJobsKeep runs of each job and site stay in the history.
	sdkJobsKeep = 50
	// sdkJobsGrace is added to the time limit before a run without an end
	// counts as interrupted (a node that stopped during the run).
	sdkJobsGrace = time.Minute
	// sdkJobsText bounds the summary and the error of a run.
	sdkJobsText = 2000
)

// SDKJobRun is a run of a job of an SDK plugin, as the administration
// shows it.
type SDKJobRun struct {
	ID         int64      `json:"id"`
	Job        string     `json:"job"`
	Site       string     `json:"site"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Manual     bool       `json:"manual"`
	DryRun     bool       `json:"dry_run"`
	StartedBy  *int64     `json:"started_by,omitempty"`
	OK         *bool      `json:"ok,omitempty"`
	Summary    string     `json:"summary"`
	Error      string     `json:"error"`
}

// SDKJob is a job of an SDK plugin with its schedule and latest runs.
type SDKJob struct {
	Name            string      `json:"name"`
	IntervalSeconds int64       `json:"interval_seconds"`
	TimeoutSeconds  int64       `json:"timeout_seconds"`
	Manual          bool        `json:"manual"`
	PerSite         bool        `json:"per_site"`
	Runs            []SDKJobRun `json:"runs"`
}

// sdkJobTimes are the interval and the time limit of a job as the wiki
// runs it: the manifest's, within the limits of the expert settings.
func (in *Instance) sdkJobTimes(j *pluginv1.Job) (interval, timeout time.Duration) {
	c := in.Config.Get()
	interval = time.Duration(max(j.GetIntervalSeconds(), int64(limits.Value(c, limits.SDKJobMinSeconds)))) * time.Second
	timeout = time.Duration(min(j.GetTimeoutSeconds(), int64(limits.Value(c, limits.SDKJobSeconds)))) * time.Second
	return interval, timeout
}

// followSDKJobs starts due jobs until the instance closes (the server).
func (in *Instance) followSDKJobs() {
	ctx := in.pluginsCtx
	in.pluginsWG.Add(1)
	safe.Go(in.Log, "SDK jobs", func() {
		defer in.pluginsWG.Done()
		t := time.NewTicker(sdkJobsTick)
		defer t.Stop()
		for {
			// a panic ends this round only; the runs go on in the background
			_ = safe.Do(in.Log, "SDK jobs: due runs", func() error { in.startDueSDKJobs(ctx, time.Now(), &in.pluginsWG); return nil })
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}

// RunDueSDKJobs starts every job that is due at now and waits for the
// runs it started (for tests).
func (in *Instance) RunDueSDKJobs(ctx context.Context, now time.Time) {
	var wg sync.WaitGroup
	in.startDueSDKJobs(ctx, now, &wg)
	wg.Wait()
}

// startDueSDKJobs starts every job that is due at now, each run in the
// background counted by wg. Nothing runs while the wiki is in maintenance
// mode, unless jobs are allowed there.
func (in *Instance) startDueSDKJobs(ctx context.Context, now time.Time, wg *sync.WaitGroup) {
	if in.SDK == nil {
		return
	}
	if m := in.Config.Get().Maintenance; m.Active() && !m.RunJobs {
		return
	}
	for _, j := range in.SDK.Jobs() {
		for _, site := range in.sdkJobSites(j.Def) {
			interval, timeout := in.sdkJobTimes(j.Def)
			run, err := in.claimSDKJob(ctx, j, site, now, interval, timeout, nil, false)
			if err != nil {
				in.Log.Warn("SDK jobs: cannot claim a run", "plugin", j.Plugin, "job", j.Def.GetName(), "site", site, "err", err)
				continue
			}
			if run == 0 {
				continue
			}
			wg.Add(1)
			safe.Go(in.Log, "SDK job "+j.Plugin+"/"+j.Def.GetName(), func() {
				defer wg.Done()
				in.runSDKJob(ctx, j, site, run, timeout, nil, false)
			})
		}
	}
}

// sdkJobSites are the sites a job runs for: every open site with
// per_site, else the site "main".
func (in *Instance) sdkJobSites(j *pluginv1.Job) []string {
	if !j.GetPerSite() {
		return []string{"main"}
	}
	sites := in.Sites()
	out := make([]string, 0, len(sites))
	for _, a := range sites {
		out = append(out, a.Site)
	}
	return out
}

// claimSDKJob records the start of a run and returns its id, or 0 when
// the job is not due (a scheduled run: its latest run started less than
// an interval ago) or runs already, here or on another node. A run whose
// time limit passed long ago is marked interrupted first.
func (in *Instance) claimSDKJob(ctx context.Context, j sdkplugins.Job, site string, now time.Time, interval, timeout time.Duration, by *int64, dryRun bool) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, in.Shared, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE sdk_job_runs SET finished_at = $4, ok = false, error = 'interrupted: the run did not end in time'
			WHERE plugin_id = $1 AND job = $2 AND site = $3 AND finished_at IS NULL AND deadline < $4`,
			j.Plugin, j.Def.GetName(), site, now.Add(-sdkJobsGrace)); err != nil {
			return err
		}
		manual := by != nil
		if !manual {
			var due bool
			if err := tx.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM sdk_job_runs WHERE plugin_id = $1 AND job = $2 AND site = $3
				AND NOT manual AND started_at > $4)`, j.Plugin, j.Def.GetName(), site, now.Add(-interval)).Scan(&due); err != nil || !due {
				return err
			}
		}
		err := tx.QueryRow(ctx, `INSERT INTO sdk_job_runs (plugin_id, job, site, started_at, deadline, manual, dry_run, started_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING RETURNING id`,
			j.Plugin, j.Def.GetName(), site, now, now.Add(timeout), manual, dryRun, by).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // runs already
		}
		return err
	})
	return id, err
}

// runSDKJob runs a claimed run within its time limit and records the end.
// by is the person of a run by hand (nil: the schedule, the plugin's own
// account).
func (in *Instance) runSDKJob(ctx context.Context, j sdkplugins.Job, site string, run int64, timeout time.Duration, by *identity.Principal, dryRun bool) {
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	who := &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PLUGIN}
	if by != nil {
		who = &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON, Provider: by.Provider, Language: by.Language,
			Person: &pluginv1.PersonRef{Id: by.UserID, Username: by.Username, DisplayName: by.DisplayName}}
	}
	res, err := in.SDK.RunJob(tctx, j.Plugin, &pluginv1.RunJobRequest{Name: j.Def.GetName(), TriggeredBy: who, DryRun: dryRun, Site: site})
	ok, summary, msg := err == nil, clip(res.GetSummary(), sdkJobsText), ""
	if err != nil {
		msg = clip(err.Error(), sdkJobsText)
		in.Log.Warn("SDK job failed", "plugin", j.Plugin, "job", j.Def.GetName(), "site", site, "err", err)
	}
	// recorded also when the instance is closing: the run is over
	ectx, ecancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer ecancel()
	if _, err := in.Shared.Exec(ectx, `UPDATE sdk_job_runs SET finished_at = now(), ok = $2, summary = $3, error = $4 WHERE id = $1`,
		run, ok, summary, msg); err != nil {
		in.Log.Error("SDK jobs: the end of a run is not recorded", "run", run, "err", err)
		return
	}
	if _, err := in.Shared.Exec(ectx, `DELETE FROM sdk_job_runs WHERE plugin_id = $1 AND job = $2 AND site = $3 AND finished_at IS NOT NULL
		AND id NOT IN (SELECT id FROM sdk_job_runs WHERE plugin_id = $1 AND job = $2 AND site = $3 ORDER BY started_at DESC, id DESC LIMIT $4)`,
		j.Plugin, j.Def.GetName(), site, sdkJobsKeep); err != nil {
		in.Log.Warn("SDK jobs: old runs not removed", "err", err)
	}
}

// RunSDKJob starts a job by hand for the site of the app (a job without
// per_site: for the site "main"), as the person p. Only a job whose
// manifest allows it (manual). With wait it returns when the run ended
// (the command line: its process ends with the request); otherwise the run
// goes on in the background. The run's id is returned.
func (a *App) RunSDKJob(ctx context.Context, p *identity.Principal, pluginID, name string, dryRun, wait bool) (int64, error) {
	in := a.Instance
	if in == nil || in.SDK == nil {
		return 0, apperr.NotFound("job")
	}
	j, ok := in.SDK.Job(pluginID, name)
	if !ok {
		return 0, apperr.NotFound("job")
	}
	if !j.Def.GetManual() {
		return 0, apperr.BadRequest("the job %s cannot be started by hand (its manifest does not allow it)", name)
	}
	site := "main"
	if j.Def.GetPerSite() {
		site = a.Site
	}
	_, timeout := in.sdkJobTimes(j.Def)
	uid := p.UserID
	run, err := in.claimSDKJob(ctx, j, site, time.Now(), 0, timeout, &uid, dryRun)
	if err != nil {
		return 0, err
	}
	if run == 0 {
		return 0, apperr.Conflict("the job %s is running", name)
	}
	if wait {
		in.runSDKJob(ctx, j, site, run, timeout, p, dryRun)
		return run, nil
	}
	in.pluginsWG.Add(1)
	safe.Go(in.Log, "SDK job "+pluginID+"/"+name, func() {
		defer in.pluginsWG.Done()
		in.runSDKJob(in.pluginsCtx, j, site, run, timeout, p, dryRun)
	})
	return run, nil
}

// SDKJobs lists the jobs of an SDK plugin with their latest runs for the
// site of the app (and the site "main" for jobs without per_site), in one
// query.
func (a *App) SDKJobs(ctx context.Context, pluginID string) ([]SDKJob, error) {
	in := a.Instance
	if in == nil || in.SDK == nil {
		return []SDKJob{}, nil
	}
	out := []SDKJob{}
	var names, sites []string
	for _, j := range in.SDK.Jobs() {
		if j.Plugin != pluginID {
			continue
		}
		interval, timeout := in.sdkJobTimes(j.Def)
		site := "main"
		if j.Def.GetPerSite() {
			site = a.Site
		}
		names, sites = append(names, j.Def.GetName()), append(sites, site)
		out = append(out, SDKJob{Name: j.Def.GetName(), IntervalSeconds: int64(interval / time.Second), TimeoutSeconds: int64(timeout / time.Second),
			Manual: j.Def.GetManual(), PerSite: j.Def.GetPerSite(), Runs: []SDKJobRun{}})
	}
	if len(out) == 0 {
		return out, nil
	}
	rows, err := in.Shared.Query(ctx, `SELECT id, job, site, started_at, finished_at, manual, dry_run, started_by, ok, summary, error FROM (
			SELECT r.*, row_number() OVER (PARTITION BY r.job ORDER BY r.started_at DESC, r.id DESC) AS n
			FROM sdk_job_runs r JOIN unnest($2::text[], $3::text[]) AS w(job, site) ON w.job = r.job AND w.site = r.site
			WHERE r.plugin_id = $1) x WHERE n <= 20 ORDER BY job, started_at DESC, id DESC`, pluginID, names, sites)
	if err != nil {
		return nil, err
	}
	runs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (SDKJobRun, error) {
		var x SDKJobRun
		err := r.Scan(&x.ID, &x.Job, &x.Site, &x.StartedAt, &x.FinishedAt, &x.Manual, &x.DryRun, &x.StartedBy, &x.OK, &x.Summary, &x.Error)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	for _, r := range runs {
		for i := range out {
			if out[i].Name == r.Job {
				out[i].Runs = append(out[i].Runs, r)
			}
		}
	}
	return out, nil
}
