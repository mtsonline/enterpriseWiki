package app

// Imports delivered by SDK plugins (manifest importers, serves Importer;
// decision of the project owner of 29.12.2026, proposal A3). An importer
// reads its source and delivers an import file: lines, files and the
// manifest (sdk/importfile.StreamWriter). The wiki builds the file in the
// folder of imports, checks it as an uploaded one and runs the full import
// with it, unchanged: dry run, questions, matching of people, writing with
// the rights of the person importing, report, undo. The plugin never
// writes into the wiki.
//
// Rules:
//   - The answers to the importer's form are checked against its schema and
//     kept only in memory while the delivery runs, never stored: they may
//     hold the access to the source. A delivery stopped by a restart is
//     marked failed and started again by the person.
//   - Every part is checked as it comes: a line is one object of the
//     format (no unknown field) in the order of the kinds, a file has the
//     SHA-256 the plugin names, nothing beyond the limits of an import file.
//   - The plugin names a point to go on from (ImportProgress.resume). When
//     its stream breaks, the wiki asks again from the last such point, at
//     most twice, and drops what came after it.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/sdk/importfile"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

const (
	// maxImportAnswers is the largest answer to the form of an importer.
	maxImportAnswers = 64 << 10
	// maxDeliveryWarnings bounds the warnings kept of a delivery.
	maxDeliveryWarnings = 200
	// maxDeliveryRetries is how often a broken delivery is asked again.
	maxDeliveryRetries = 2
	// deliveryBeat is how often a delivery shows that it is alive; one
	// silent for staleDelivery was stopped by a restart.
	deliveryBeat  = time.Minute
	staleDelivery = 5 * time.Minute
)

// ImporterInfo is an importer of a plugin.
type ImporterInfo struct {
	Plugin      string            `json:"plugin"`
	Name        string            `json:"name"`
	Label       map[string]string `json:"label"`
	Description map[string]string `json:"description,omitempty"`
}

// ImporterForm is what a person fills in before an importer delivers:
// the form (a JSON schema) and what the importer covers and what not.
type ImporterForm struct {
	Form json.RawMessage `json:"form"`
	// Params: the fields of the form, as the controls of blocks show them
	Params     []content.MacroParam `json:"params"`
	Covered    []string             `json:"covered"`
	NotCovered []string             `json:"not_covered"`
}

// deliveryInfo is kept with the run (import_runs.delivery).
type deliveryInfo struct {
	Plugin   string   `json:"plugin"`
	Importer string   `json:"importer"`
	Warnings []string `json:"warnings"`
}

// Importers lists the importers of the plugins that run.
func (a *App) Importers(ctx context.Context) ([]ImporterInfo, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	out := []ImporterInfo{}
	if a.Instance == nil {
		return out, nil
	}
	for _, i := range a.Instance.SDK.Importers() {
		out = append(out, ImporterInfo{Plugin: i.Plugin, Name: i.Def.GetName(), Label: i.Def.GetLabel().GetText(), Description: i.Def.GetDescription().GetText()})
	}
	return out, nil
}

// importer finds an importer of a running plugin.
func (a *App) importer(plugin, name string) (sdkplugins.Importer, error) {
	if a.Instance != nil {
		for _, i := range a.Instance.SDK.Importers() {
			if i.Plugin == plugin && i.Def.GetName() == name {
				return i, nil
			}
		}
	}
	return sdkplugins.Importer{}, apperr.NotFound("importer")
}

// importerCall is the call for the person of ctx.
func (a *App) importerCall(ctx context.Context) (sdkhost.Call, error) {
	p := identity.From(ctx)
	if p.ID() <= 0 {
		return sdkhost.Call{}, apperr.ErrUnauthorized
	}
	return sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}, nil
}

// DescribeImporter asks the plugin for the form and the coverage of an
// importer, for the person of ctx.
func (a *App) DescribeImporter(ctx context.Context, plugin, name string) (*ImporterForm, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if _, err := a.importer(plugin, name); err != nil {
		return nil, err
	}
	call, err := a.importerCall(ctx)
	if err != nil {
		return nil, err
	}
	res, err := a.Instance.SDK.DescribeImport(ctx, plugin, name, call)
	if err != nil {
		a.Log.Warn("an importer did not describe itself", "plugin", plugin, "importer", name, "err", err)
		return nil, apperr.Busy("the plugin did not answer; try again later")
	}
	form := res.GetForm().GetJson()
	if _, err := sdkplugins.CompileQuestions(form); err != nil {
		return nil, apperr.Busy("the plugin gave a form the wiki cannot use: %v", err)
	}
	if strings.TrimSpace(form) == "" {
		form = `{"type": "object", "properties": {}}`
	}
	return &ImporterForm{Form: json.RawMessage(form), Params: schemaParams(form), Covered: nonNil(res.GetCovered()), NotCovered: nonNil(res.GetNotCovered())}, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// StartPluginImport checks the answers against the importer's form and
// starts the delivery for the person of ctx; the run shows its progress
// (state delivering) and goes on to the dry run like an uploaded file.
func (a *App) StartPluginImport(ctx context.Context, plugin, name string, answers map[string]string) (*ImportRun, error) {
	if err := requireImport(ctx); err != nil {
		return nil, err
	}
	if _, err := a.importer(plugin, name); err != nil {
		return nil, err
	}
	call, err := a.importerCall(ctx)
	if err != nil {
		return nil, err
	}
	size := 0
	for k, v := range answers {
		size += len(k) + len(v)
	}
	if size > maxImportAnswers {
		return nil, apperr.BadRequest("the answers are a JSON object of at most %d KB", maxImportAnswers>>10)
	}
	res, err := a.Instance.SDK.DescribeImport(ctx, plugin, name, call)
	if err != nil {
		return nil, apperr.Busy("the plugin did not answer; try again later")
	}
	form := res.GetForm().GetJson()
	schema, err := sdkplugins.CompileQuestions(form)
	if err != nil {
		return nil, apperr.Busy("the plugin gave a form the wiki cannot use: %v", err)
	}
	// the answers typed by the form (as for the questions of templates)
	raw := []byte("{}")
	if schema != nil {
		if raw, err = paramsJSON(form, answers); err != nil {
			return nil, apperr.BadRequest("the answers do not fit the form of the importer")
		}
		var v any
		if json.Unmarshal(raw, &v) != nil || schema.Validate(v) != nil {
			return nil, apperr.BadRequest("the answers do not fit the form of the importer")
		}
	} else if len(answers) > 0 {
		return nil, apperr.BadRequest("the answers do not fit the form of the importer")
	}
	if err := os.MkdirAll(a.importDir(), 0o700); err != nil {
		return nil, err
	}
	info, err := json.Marshal(deliveryInfo{Plugin: plugin, Importer: name, Warnings: []string{}})
	if err != nil {
		return nil, err
	}
	var id int64
	err = db.Tx(ctx, a.DB, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO import_runs (created_by, file_name, state, delivery) VALUES ($1, $2, 'delivering', $3) RETURNING id`,
			uidOf(ctx), plugin+"."+name+".ewikiimport", info).Scan(&id); err != nil {
			return err
		}
		// the answers stay out of the audit log: they may hold the access
		return audit.Log(ctx, tx, "import.plugin", "import", id, nil, map[string]any{"plugin": plugin, "importer": name})
	})
	if err != nil {
		return nil, err
	}
	// the delivery belongs to the run, not to the request that started it
	dctx := identity.With(context.WithoutCancel(ctx), identity.From(ctx))
	safe.Go(a.Log, "delivery of an import by a plugin", func() {
		a.deliverImport(dctx, id, plugin, name, string(raw), call)
	})
	return a.importRun(ctx, id)
}

// deliverImport receives the delivery and builds the file; it ends the
// run as queued (the dry run follows) or failed.
func (a *App) deliverImport(ctx context.Context, id int64, plugin, name, answers string, call sdkhost.Call) {
	cfg := a.Config.Get()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.ImportDeliverHours))*time.Hour)
	defer cancel()
	d := &delivery{a: a, id: id, maxLine: int(limits.Bytes(cfg, limits.ImportLineKB)), maxBytes: limits.Bytes(cfg, limits.ImportFileMB),
		maxEntries: int(limits.Value(cfg, limits.ImportEntries)), files: map[string]int{}, info: deliveryInfo{Plugin: plugin, Importer: name, Warnings: []string{}}}
	err := d.run(ctx, func(resume string) error {
		return a.Instance.SDK.Import(ctx, plugin, &pluginv1.ImportRequest{Importer: name, AnswersJson: answers, Resume: resume}, call, d.recv)
	})
	if err == nil {
		err = d.finish(ctx)
	}
	d.cleanup()
	if err != nil {
		_ = os.Remove(a.importPath(id))
		msg := err.Error()
		var refused deliveryRefused
		if !errors.As(err, &refused) {
			a.Log.Warn("a delivery of an import by a plugin failed", "run", id, "plugin", plugin, "err", err)
			msg = "the delivery of the plugin broke off: " + shorten(msg, 500)
		}
		if _, uerr := a.DB.Exec(context.WithoutCancel(ctx), `UPDATE import_runs SET state = 'failed', error = $2, delivery = $3, updated_at = now()
			WHERE id = $1 AND state = 'delivering'`, id, shorten(msg, 1000), d.infoJSON()); uerr != nil {
			a.Log.Error("ending a delivery", "run", id, "err", uerr)
		}
		return
	}
	a.Workers.Trigger(JobImportCheck)
}

// deliveryRefused is a part of a delivery the wiki refuses (named to the
// person as it is).
type deliveryRefused struct{ msg string }

func (r deliveryRefused) Error() string { return r.msg }

func refuse(format string, a ...any) error { return deliveryRefused{fmt.Sprintf(format, a...)} }

// delivery collects a delivery: the lines in a temporary file, each file
// once under its SHA-256, and points to go on from.
type delivery struct {
	a          *App
	id         int64
	maxLine    int
	maxBytes   int64
	maxEntries int

	lines    *os.File
	lineEnd  int64 // bytes of the lines received
	lastKind int
	// files in the order they came, each once (sum -> index in order)
	order []string
	files map[string]int
	bytes int64 // lines and files

	blob     *os.File
	blobHash []byte
	blobSize int64
	hasher   interface {
		io.Writer
		Sum([]byte) []byte
		Reset()
	}

	manifest *importfile.Manifest
	report   []byte

	// the last point to go on from, with the state then
	resume   string
	mark     mark
	progress time.Time
	beat     time.Time
	info     deliveryInfo
}

type mark struct {
	lineEnd  int64
	lastKind int
	files    int
	bytes    int64
}

func (d *delivery) dir() string {
	return filepath.Join(d.a.importDir(), fmt.Sprintf("%d.delivery", d.id))
}

// run asks the plugin, and again from the last point to go on from when
// the stream broke (not when the wiki refused a part).
func (d *delivery) run(ctx context.Context, ask func(resume string) error) error {
	if err := os.MkdirAll(d.dir(), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(d.dir(), "content.jsonl"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	d.lines = f
	d.hasher = sha256.New()
	for try := 0; ; try++ {
		err := ask(d.resume)
		if err == nil {
			if d.manifest == nil {
				return refuse("the plugin ended the delivery without a manifest")
			}
			return nil
		}
		var refused deliveryRefused
		if errors.As(err, &refused) || ctx.Err() != nil || d.resume == "" || try >= maxDeliveryRetries {
			return err
		}
		d.a.Log.Info("a delivery of an import broke off, asked again", "run", d.id, "err", err)
		if err := d.back(); err != nil {
			return err
		}
	}
}

// back drops what came after the last point to go on from.
func (d *delivery) back() error {
	if err := d.lines.Truncate(d.mark.lineEnd); err != nil {
		return err
	}
	if _, err := d.lines.Seek(d.mark.lineEnd, io.SeekStart); err != nil {
		return err
	}
	for _, sum := range d.order[d.mark.files:] {
		delete(d.files, sum)
		_ = os.Remove(filepath.Join(d.dir(), sum))
	}
	d.order = d.order[:d.mark.files]
	d.lineEnd, d.lastKind, d.bytes = d.mark.lineEnd, d.mark.lastKind, d.mark.bytes
	d.manifest, d.report = nil, nil
	d.dropBlob()
	return nil
}

// recv checks and keeps one part.
func (d *delivery) recv(item *pluginv1.ImportItem) error {
	if d.manifest != nil {
		return refuse("the plugin sent more after the manifest")
	}
	d.alive()
	switch x := item.GetItem().(type) {
	case *pluginv1.ImportItem_Line:
		return d.line(x.Line.GetJson())
	case *pluginv1.ImportItem_Blob:
		return d.blobPart(x.Blob)
	case *pluginv1.ImportItem_Manifest:
		return d.end(x.Manifest)
	case *pluginv1.ImportItem_Progress:
		return d.progressed(x.Progress)
	case *pluginv1.ImportItem_Warning:
		if len(d.info.Warnings) < maxDeliveryWarnings {
			w := strings.TrimSpace(x.Warning.GetMessage())
			if src := x.Warning.GetSourceId(); src != "" {
				w = src + ": " + w
			}
			d.info.Warnings = append(d.info.Warnings, shorten(w, 500))
		}
		return nil
	}
	return refuse("the plugin sent a part the wiki does not know")
}

// line checks a line as a reader of the format would (one object, no
// unknown field, a known kind in the order of the kinds) and keeps it.
func (d *delivery) line(raw string) error {
	if d.blob != nil {
		return refuse("a line came in the middle of a file")
	}
	if len(raw) > d.maxLine {
		return refuse("a line is larger than %d KB (limit %s)", d.maxLine>>10, limits.ImportLineKB)
	}
	var l importfile.Line
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil || dec.More() {
		return refuse("a line is not an object of the import file: %v", err)
	}
	idx := importfile.KindIndex(l.Kind)
	switch {
	case idx < 0:
		return refuse("a line of the unknown kind %q", l.Kind)
	case idx < d.lastKind:
		return refuse("a line of kind %q after a line of kind %q", l.Kind, importfile.Kinds[d.lastKind])
	}
	d.lastKind = idx
	if err := d.add(int64(len(raw) + 1)); err != nil {
		return err
	}
	if _, err := d.lines.WriteString(raw + "\n"); err != nil {
		return err
	}
	d.lineEnd += int64(len(raw) + 1)
	return nil
}

// add counts bytes against the limit of an import file.
func (d *delivery) add(n int64) error {
	d.bytes += n
	if d.bytes > d.maxBytes {
		return refuse("the import file is larger than %d MB (limit %s)", d.maxBytes>>20, limits.ImportFileMB)
	}
	return nil
}

// blobPart keeps a part of a file; the last part names its SHA-256, which
// must be the one of the content.
func (d *delivery) blobPart(b *pluginv1.ImportBlob) error {
	if d.blob == nil {
		if len(d.order)+3 >= d.maxEntries {
			return refuse("the import file holds more than %d entries (limit %s)", d.maxEntries, limits.ImportEntries)
		}
		f, err := os.CreateTemp(d.dir(), "blob-*")
		if err != nil {
			return err
		}
		d.blob, d.blobSize = f, 0
		d.hasher.Reset()
	}
	if err := d.add(int64(len(b.GetData()))); err != nil {
		return err
	}
	if _, err := d.blob.Write(b.GetData()); err != nil {
		return err
	}
	_, _ = d.hasher.Write(b.GetData())
	d.blobSize += int64(len(b.GetData()))
	if !b.GetLast() {
		return nil
	}
	sum := hex.EncodeToString(d.hasher.Sum(nil))
	if !strings.EqualFold(b.GetSha256(), sum) {
		d.dropBlob()
		return refuse("a file does not have the SHA-256 the plugin named (%s)", shorten(b.GetSha256(), 64))
	}
	name := d.blob.Name()
	if err := d.blob.Close(); err != nil {
		return err
	}
	d.blob = nil
	if _, ok := d.files[sum]; ok {
		_ = os.Remove(name)
		d.bytes -= d.blobSize // the same content is kept once
		return nil
	}
	if err := os.Rename(name, filepath.Join(d.dir(), sum)); err != nil {
		return err
	}
	d.files[sum] = len(d.order)
	d.order = append(d.order, sum)
	return nil
}

func (d *delivery) dropBlob() {
	if d.blob != nil {
		_ = d.blob.Close()
		_ = os.Remove(d.blob.Name())
		d.blob = nil
	}
}

// end keeps the manifest and the report.
func (d *delivery) end(m *pluginv1.ImportManifest) error {
	if d.blob != nil {
		return refuse("the manifest came in the middle of a file")
	}
	if len(m.GetManifestJson()) > 1<<20 || len(m.GetReportJson()) > 1<<20 {
		return refuse("the manifest and the report have at most 1 MB each")
	}
	var man importfile.Manifest
	dec := json.NewDecoder(strings.NewReader(m.GetManifestJson()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&man); err != nil {
		return refuse("the manifest is not the manifest of an import file: %v", err)
	}
	if r := strings.TrimSpace(m.GetReportJson()); r != "" {
		if !json.Valid([]byte(r)) {
			return refuse("the report is not JSON")
		}
		d.report = []byte(r)
	}
	d.manifest = &man
	return nil
}

// progressed shows the progress and keeps a point to go on from.
func (d *delivery) progressed(p *pluginv1.ImportProgress) error {
	if r := p.GetResume(); r != "" && d.blob == nil {
		if len(r) > 4096 {
			return refuse("a point to go on from has at most 4 KB")
		}
		d.resume = r
		d.mark = mark{lineEnd: d.lineEnd, lastKind: d.lastKind, files: len(d.order), bytes: d.bytes}
	}
	if p.GetTotal() > 0 && time.Since(d.progress) > 2*time.Second {
		d.progress = time.Now()
		done := min(max(p.GetDone(), 0), p.GetTotal())
		_, _ = d.a.DB.Exec(context.Background(), `UPDATE import_runs SET progress = $2, updated_at = now() WHERE id = $1 AND state = 'delivering'`,
			d.id, done*1000/p.GetTotal())
		d.beat = d.progress
	}
	return nil
}

// alive shows that the delivery runs (a stopped one is found by its age).
func (d *delivery) alive() {
	if time.Since(d.beat) < deliveryBeat {
		return
	}
	d.beat = time.Now()
	_, _ = d.a.DB.Exec(context.Background(), `UPDATE import_runs SET updated_at = now() WHERE id = $1 AND state = 'delivering'`, d.id)
}

func (d *delivery) infoJSON() []byte {
	b, _ := json.Marshal(d.info)
	return b
}

// finish builds the import file from the lines and files (the writer of
// the format checks the order again and fills in the manifest) and queues
// the dry run.
func (d *delivery) finish(ctx context.Context) error {
	path := d.a.importPath(d.id)
	w, err := importfile.Create(path)
	if err != nil {
		return err
	}
	if err := d.write(w); err != nil {
		w.Abort()
		return err
	}
	if err := w.Close(d.manifest, d.report); err != nil {
		return err
	}
	sum, err := fileSum(path)
	if err != nil {
		return err
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() > d.maxBytes {
		return refuse("the import file is larger than %d MB (limit %s)", d.maxBytes>>20, limits.ImportFileMB)
	}
	return db.Tx(ctx, d.a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE import_runs SET state = 'queued', file_sha256 = $2, file_bytes = $3, received = $3, progress = 0,
			delivery = $4, updated_at = now() WHERE id = $1 AND state = 'delivering'`, d.id, sum, st.Size(), d.infoJSON())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return refuse("the run was deleted or stopped while the plugin delivered")
		}
		return audit.Log(ctx, tx, "import.delivered", "import", d.id, nil, map[string]any{"sha256": sum, "bytes": st.Size(),
			"lines": d.lineEnd, "files": len(d.order), "warnings": len(d.info.Warnings)})
	})
}

// write adds the lines and the files to the writer.
func (d *delivery) write(w *importfile.Writer) error {
	if _, err := d.lines.Seek(0, io.SeekStart); err != nil {
		return err
	}
	sc := bufio.NewScanner(io.LimitReader(d.lines, d.lineEnd))
	sc.Buffer(make([]byte, 0, 1<<16), d.maxLine+1)
	for sc.Scan() {
		var l importfile.Line
		if err := json.NewDecoder(bytes.NewReader(sc.Bytes())).Decode(&l); err != nil {
			return err
		}
		if err := w.Add(&l); err != nil {
			return refuse("%v", err)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for _, sum := range d.order {
		f, err := os.Open(filepath.Join(d.dir(), sum)) // #nosec G304 -- a file of the delivery, named by its checked SHA-256
		if err != nil {
			return err
		}
		got, _, err := w.AddFile(f)
		_ = f.Close()
		if err != nil {
			return err
		}
		if got != sum {
			return fmt.Errorf("file %s changed on disk", sum)
		}
	}
	return nil
}

// cleanup removes the temporary files of the delivery.
func (d *delivery) cleanup() {
	d.dropBlob()
	if d.lines != nil {
		_ = d.lines.Close()
	}
	_ = os.RemoveAll(d.dir())
}

// failStaleDeliveries marks deliveries that showed no life for a while as
// failed (stopped by a restart: their answers were only in memory).
func (a *App) failStaleDeliveries(ctx context.Context) error {
	_, err := a.DB.Exec(ctx, `UPDATE import_runs SET state = 'failed', updated_at = now(),
		error = 'the delivery of the plugin stopped (the server restarted); start it again'
		WHERE state = 'delivering' AND updated_at < now() - make_interval(secs => $1)`, staleDelivery.Seconds())
	return err
}

// shorten cuts s to at most n bytes at a rune boundary.
func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}
