package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
	"github.com/mtsonline/enterprisewiki/internal/version"
)

// The probe before an update of the wiki (plan P5e): the update scripts
// run the new program's probe (internal/sdkverify/probe.go) before they
// switch over; it leaves its result in contract.ProbeFile below the
// storage path. The new wiki keeps it with each package at its first start
// (SDKVerifyRecord.Probe), so the administration shows how the installed
// plugins did with this version, and removes the file.

// SDKProbeRecord is the probe of a package by the program of a newer wiki
// before the update to it.
type SDKProbeRecord struct {
	Result  *contract.Result `json:"result"`
	Version string           `json:"version"`
	Commit  string           `json:"commit"`
	At      time.Time        `json:"at"`
}

// TakeSDKProbe keeps the result of the probe with the packages, when this
// program is the one that probed; a result of another program is removed
// unused (the update did not happen, or another one followed).
func (in *Instance) TakeSDKProbe(ctx context.Context) {
	file := filepath.Join(in.Config.Get().Storage.Path, contract.ProbeFile)
	raw, err := os.ReadFile(file) // #nosec G304 -- a fixed name below the storage path
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		in.Log.Warn("the result of the probe before the update cannot be read", "file", file, "err", err)
		return
	}
	var p contract.Probe
	if err := json.Unmarshal(raw, &p); err != nil {
		in.Log.Warn("the result of the probe before the update is not readable; it stays for a look", "file", file, "err", err)
		return
	}
	if p.Version != version.Version || p.Commit != version.Commit {
		in.Log.Info("the result of a probe by another program is removed", "probed_by", p.Version)
		_ = os.Remove(file)
		return
	}
	at, _ := time.Parse(time.RFC3339, p.At)
	err = pgx.BeginFunc(ctx, in.Shared, func(tx pgx.Tx) error {
		for _, pl := range p.Plugins {
			rec, err := json.Marshal(SDKProbeRecord{Result: pl.Result, Version: p.Version, Commit: p.Commit, At: at})
			if err != nil {
				return err
			}
			// the record of exactly the package probed; the latest check
			// (and its proof of going back) stays as it is
			if _, err := tx.Exec(ctx, `UPDATE sdk_packages SET verify = jsonb_set(coalesce(verify, '{}'::jsonb), '{probe}', $3::jsonb)
				WHERE id=$1 AND sha256=$2`, pl.PackageID, pl.SHA256, rec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		in.Log.Warn("the result of the probe before the update could not be kept; the file stays", "err", err)
		return
	}
	if err := os.Remove(file); err != nil {
		in.Log.Warn("the result of the probe before the update was kept but its file stays", "file", file, "err", err)
	}
}
