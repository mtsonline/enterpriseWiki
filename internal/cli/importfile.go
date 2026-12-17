package cli

// ewiki import upload|resume: an import file is uploaded through the API
// in parts (core.import.upload, core.import.upload.part), so the same
// checks and audit apply as in the browser. The other import commands
// come from the action register.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/app"
)

const importUsage = `usage: ewiki import upload FILE --sha256 SUM [--as USER]
       ewiki import resume RUN-ID FILE [--as USER]`

// importCmd uploads an import file (upload) or goes on with an
// interrupted upload from where it stands (resume).
func (e *env) importCmd(args []string) error {
	as, sum := "", ""
	var pos []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--as", "--sha256":
			if i+1 >= len(args) {
				return errors.New(importUsage)
			}
			if args[i] == "--as" {
				as = args[i+1]
			} else {
				sum = args[i+1]
			}
			i++
		default:
			pos = append(pos, args[i])
		}
	}
	switch {
	case len(pos) == 2 && pos[0] == "upload" && sum != "":
		return e.importUpload(pos[1], 0, sum, as)
	case len(pos) == 3 && pos[0] == "resume":
		id, err := strconv.ParseInt(pos[1], 10, 64)
		if err != nil || id <= 0 {
			return errors.New(importUsage)
		}
		return e.importUpload(pos[2], id, "", as)
	}
	return errors.New(importUsage)
}

// importUpload sends the file in parts of the size the wiki names; with
// id it goes on with that run from where it stands.
func (e *env) importUpload(path string, id int64, sum, as string) error {
	f, err := os.Open(path) // #nosec G304 -- a file the operator names on the command line
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return e.withApp(false, func(ctx context.Context, a *app.App) error {
		p, err := e.principal(ctx, a, as)
		if err != nil {
			return err
		}
		call := func(method, url string, body []byte, ct string) (*app.ImportRun, error) {
			code, out, _ := serveInProcess(ctx, a, p, method, url, body, ct)
			if code >= 400 {
				e.ewrite(out)
				return nil, fmt.Errorf("HTTP %d", code)
			}
			var run app.ImportRun
			return &run, json.Unmarshal(out, &run)
		}
		var run *app.ImportRun
		if id == 0 {
			body, err := json.Marshal(map[string]any{"name": filepath.Base(path), "bytes": st.Size(), "sha256": sum})
			if err != nil {
				return err
			}
			run, err = call("POST", "/api/v1/admin/imports", body, "application/json")
			if err != nil {
				return err
			}
		} else if run, err = call("GET", fmt.Sprintf("/api/v1/admin/imports/%d", id), nil, "application/json"); err != nil {
			return err
		}
		if run.Bytes != st.Size() {
			return fmt.Errorf("the file has %d bytes, the upload %d", st.Size(), run.Bytes)
		}
		buf := make([]byte, run.ChunkBytes)
		for run.State == "uploading" {
			n, err := f.ReadAt(buf[:min(run.ChunkBytes, run.Bytes-run.Received)], run.Received)
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			if n == 0 {
				return errors.New("the file ended before the upload was complete")
			}
			if run, err = call("PUT", fmt.Sprintf("/api/v1/admin/imports/%d/data?offset=%d", run.ID, run.Received), buf[:n], "application/octet-stream"); err != nil {
				return err
			}
			e.eprintf("%d / %d bytes\n", run.Received, run.Bytes)
		}
		printJSON(e.stdout, run)
		return nil
	})
}
