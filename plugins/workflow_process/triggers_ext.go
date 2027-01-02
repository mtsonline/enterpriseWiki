package workflow_process

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/webhook"
)

// Triggers of extensions (SDK plugins, manifest: workflow_triggers). The
// worker asks the extension for new matches at the interval it declares
// and starts one case per match with the rights of the definer, like a
// schedule. Rules:
//
//   - A poll is claimed first (next_at moves on before the extension is
//     asked), so two workers never ask for the same trigger at once.
//   - The cursor moves on only when every match of the answer started a
//     case or had started one before; otherwise the next poll asks again
//     from the old cursor. A match starts a case only once (its id is the
//     reference in plugin_workflow_fired), so nothing is lost and nothing
//     starts twice.
//   - The answer of the extension is checked by the wiki before (number,
//     ids, data, cursor); its data goes into the case as trigger.data.*.

// pollBatch is the most triggers asked in one run of the worker.
const pollBatch = 50

// pollRetry is the wait when the extension of a trigger is not available.
const pollRetry = 5 * time.Minute

// pollExts asks the due triggers of extensions for new matches.
func (pl *Plugin) pollExts(ctx context.Context) error {
	src := pl.host.Content.WorkflowExtSource()
	if src == nil {
		return nil
	}
	every := map[string]time.Duration{}
	for _, t := range src.WorkflowExtTypes() {
		if t.Kind == "trigger" && t.PollSeconds > 0 {
			every[t.ID] = time.Duration(t.PollSeconds) * time.Second
		}
	}
	// acl: internal – worker of triggers
	rows, err := pl.host.DB.Query(ctx, `SELECT p.element_id, p.trigger_id FROM plugin_workflow_polls p
		JOIN plugin_workflow_triggers t ON t.element_id=p.element_id AND t.trigger_id=p.trigger_id
		WHERE p.next_at <= now() ORDER BY p.next_at LIMIT $1`, pollBatch)
	if err != nil {
		return err
	}
	type due struct {
		element int64
		trigger string
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
		var d due
		return d, r.Scan(&d.element, &d.trigger)
	})
	if err != nil {
		return err
	}
	for _, d := range list {
		if err := pl.pollExt(ctx, src, every, d.element, d.trigger); err != nil {
			if errors.Is(err, errSkip) {
				continue
			}
			pl.host.Log.Warn("trigger of an extension not asked", "workflow", d.element, "trigger", d.trigger, "err", err)
			pl.noteTrigger(ctx, d.element, d.trigger, err.Error())
		}
	}
	return nil
}

// pollExt asks one trigger of an extension and starts its cases.
func (pl *Plugin) pollExt(ctx context.Context, src content.WorkflowExtSource, every map[string]time.Duration, element int64, trigger string) error {
	def, _, definer, err := pl.definitionBy(ctx, element, "")
	if err != nil {
		return errSkip // the workflow is gone
	}
	t := def.Trigger(trigger)
	if t == nil || t.Off || t.Type != TrigExt || t.Ext == nil {
		return errSkip
	}
	interval, ok := every[t.Ext.Type]
	if !ok {
		interval = pollRetry
	}
	// claim the poll (and set the next one) before the extension is asked
	var cursor, hash string
	err = pl.host.DB.QueryRow(ctx, `UPDATE plugin_workflow_polls SET next_at = now() + make_interval(secs => $3)
		WHERE element_id=$1 AND trigger_id=$2 AND next_at <= now() RETURNING cursor, spec_hash`, element, trigger, interval.Seconds()).Scan(&cursor, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return errSkip // another worker has it
	}
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no usable extension offers the trigger %s", t.Ext.Type)
	}
	if hash != extHash(t.Ext) {
		return errSkip // the workflow was just saved; its triggers are copied again
	}
	pctx, err := pl.as(ctx, definer, element)
	if err != nil {
		return err
	}
	res, err := src.PollWorkflowTrigger(pctx, content.WorkflowPollCall{Type: t.Ext.Type, WorkflowID: element, Config: t.Ext.Config, Cursor: cursor})
	if err != nil {
		return err
	}
	now := time.Now()
	for _, m := range res.Matches {
		tv := triggerVars(t, webhook.Event{Name: t.Ext.Type, OccurredAt: now, Data: m.Data})
		if err := pl.startByTrigger(pctx, element, def, t, "ext:"+m.ID, tv, 0); err != nil && !errors.Is(err, errSkip) {
			return err // the cursor stays: the next poll asks again
		}
	}
	if _, err := pl.host.DB.Exec(ctx, `UPDATE plugin_workflow_polls SET cursor=$3 WHERE element_id=$1 AND trigger_id=$2 AND spec_hash=$4`,
		element, trigger, res.Cursor, hash); err != nil {
		return err
	}
	pl.noteTrigger(ctx, element, trigger, "")
	return nil
}
