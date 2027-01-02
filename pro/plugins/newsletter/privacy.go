package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"google.golang.org/grpc"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// ExportPersonalData gives a person of the wiki what the plugin keeps
// about them: the contacts with their primary address, and which contacts
// and issues they added, wrote or sent (ids and times, not the texts of
// others).
func (n *newsletter) ExportPersonalData(req *pluginv1.PersonalDataRequest, s grpc.ServerStreamingServer[pluginv1.PersonalDataPart]) error {
	db := n.database()
	if db == nil {
		return errors.New("not started")
	}
	ctx := s.Context()
	who, addr := req.GetPerson().GetId(), req.GetPerson().GetEmail()
	// a site with accounts of its own names it in the scope; with shared
	// accounts the person belongs to every site
	scope := req.GetPerson().GetScope().GetSite()
	out := map[string]any{}
	// $1: the scope's site or '', $2: the address or the person's id
	queries := map[string]struct {
		sql string
		arg any
	}{
		"contacts_with_your_address": {`SELECT newsletter, id, name, added_at FROM contacts WHERE ($1 = '' OR site = $1) AND state IN ('active', 'pending') AND lower(address) = lower($2) AND $2 <> '' ORDER BY id LIMIT 10000`, addr},
		"contacts_you_added":         {`SELECT newsletter, id, '' , added_at FROM contacts WHERE ($1 = '' OR site = $1) AND added_by = $2 AND $2 > 0 ORDER BY id LIMIT 10000`, who},
		"issues_you_wrote_or_sent":   {`SELECT newsletter, id, subject, created_at FROM issues WHERE ($1 = '' OR site = $1) AND (created_by = $2 OR sent_by = $2) AND $2 > 0 ORDER BY id LIMIT 10000`, who},
	}
	for key, q := range queries {
		rows, err := db.QueryContext(ctx, q.sql, scope, q.arg)
		if err != nil {
			return err
		}
		list := []map[string]any{}
		for rows.Next() {
			var nl, id int64
			var text string
			var at sql.NullTime
			if err := rows.Scan(&nl, &id, &text, &at); err != nil {
				_ = rows.Close()
				return err
			}
			list = append(list, map[string]any{"newsletter": nl, "id": id, "text": text, "at": at.Time})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		out[key] = list
	}
	data, err := json.Marshal(out)
	if err != nil {
		return err
	}
	if err := s.Send(&pluginv1.PersonalDataPart{Part: &pluginv1.PersonalDataPart_File{File: &pluginv1.ExportHead{Name: "newsletter.json", ContentType: "application/json"}}}); err != nil {
		return err
	}
	return s.Send(&pluginv1.PersonalDataPart{Part: &pluginv1.PersonalDataPart_Chunk{Chunk: &pluginv1.Chunk{Data: data}}})
}

// ErasePersonalData ends the contacts with the person's primary address
// (only the hash stays) and removes the person from what they added,
// wrote or sent. Asked again, nothing is left to do.
func (n *newsletter) ErasePersonalData(ctx context.Context, req *pluginv1.ErasePersonalDataRequest) (*pluginv1.ErasePersonalDataResponse, error) {
	db := n.database()
	if db == nil {
		return nil, errors.New("not started")
	}
	who, addr := req.GetPerson().GetId(), req.GetPerson().GetEmail()
	scope := req.GetPerson().GetScope().GetSite()
	var erased, anonymised int64
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		if addr != "" {
			res, err := tx.ExecContext(ctx, leaveContact+` WHERE ($2 = '' OR site = $2) AND state = 'active' AND lower(address) = lower($1)`, addr, scope)
			if err != nil {
				return err
			}
			erased, _ = res.RowsAffected()
			// a sign-up that was never confirmed gave no consent: it goes
			res, err = tx.ExecContext(ctx, `DELETE FROM contacts WHERE ($2 = '' OR site = $2) AND state = 'pending' AND lower(address) = lower($1)`, addr, scope)
			if err != nil {
				return err
			}
			k, _ := res.RowsAffected()
			erased += k
			// the links to the page of one's subscriptions name nothing any more
			ah := addressHash(addr)
			if _, err := tx.ExecContext(ctx, `DELETE FROM preference_links WHERE ($2 = '' OR site = $2) AND address_hash = $1`, ah[:], scope); err != nil {
				return err
			}
		}
		if who <= 0 {
			return nil
		}
		for _, q := range []string{
			`UPDATE contacts SET added_by = NULL WHERE ($2 = '' OR site = $2) AND added_by = $1`,
			`UPDATE issues SET created_by = NULL WHERE ($2 = '' OR site = $2) AND created_by = $1`,
			`UPDATE issues SET sent_by = NULL WHERE ($2 = '' OR site = $2) AND sent_by = $1`,
			`UPDATE audience SET added_by = NULL WHERE ($2 = '' OR site = $2) AND added_by = $1`,
			// a person chosen as a recipient is no longer one
			`DELETE FROM audience WHERE ($2 = '' OR site = $2) AND kind = 'person' AND ref = $1`,
		} {
			res, err := tx.ExecContext(ctx, q, who, scope)
			if err != nil {
				return err
			}
			k, _ := res.RowsAffected()
			anonymised += k
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pluginv1.ErasePersonalDataResponse{Erased: erased, Anonymised: anonymised}, nil
}
