package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkPersonData keeps the SDK plugins' own data about people (manifest:
// person_data; plan-sdk-daten-verbindungen.md, part 1b) in the table
// plugin_person_data of the site of the call:
//
//   - only in a call of a signed-in person, and only that person's data:
//     a plugin never reads or writes what it keeps about someone else, so
//     it cannot show another person's settings in a session (jobs and
//     events, without a person, have no site and get nothing);
//   - only keys of its manifest, each value a JSON object checked against
//     the key's schema, at most personDataBytes;
//   - written optimistically: base 0 creates, otherwise the version must
//     match (Aborted on a conflict);
//   - never written for the demo visitor, whose account all visitors
//     share (as the other data of that account).
//
// The wiki counts, copies and erases these values with the person (kind
// core.plugin_data); the plugin does nothing for that.
type sdkPersonData struct{ in *Instance }

// personDataBytes is the largest value (as the table checks it too).
const personDataBytes = 32 << 10

// person returns the site of the call and the account of its person; the
// reference, if given, must be that person.
func (b sdkPersonData) person(q sdkhost.PeopleQuery, ref *pluginv1.PersonRef) (*App, int64, error) {
	if q.Caller == nil {
		return nil, 0, status.Error(codes.FailedPrecondition, "the data of a person are reached only in a call of that person")
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	a := b.in.Site(q.Caller.Site)
	if !ok || p == nil || a == nil || p.UserID <= 0 {
		return nil, 0, status.Error(codes.PermissionDenied, "only a signed-in person has data of plugins")
	}
	if ref.GetScope().GetInstance() != "" || (ref.GetId() != 0 && ref.GetId() != p.UserID) {
		return nil, 0, status.Error(codes.PermissionDenied, "a plugin reaches only the data of the person of the call")
	}
	return a, p.UserID, nil
}

// GetPersonData implements sdkhost.PersonDataBackend.
func (b sdkPersonData) GetPersonData(ctx context.Context, q sdkhost.PeopleQuery, ref *pluginv1.PersonRef, key string) (*pluginv1.PersonData, error) {
	a, uid, err := b.person(q, ref)
	if err != nil {
		return nil, err
	}
	if _, err := b.in.SDK.PersonDataSchema(q.PluginID, key); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	var value string
	var version int64
	err = a.DB.QueryRow(ctx, `SELECT value::text, version FROM plugin_person_data WHERE plugin_id = $1 AND user_id = $2 AND name = $3`,
		q.PluginID, uid, key).Scan(&value, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "no value yet")
	}
	if err != nil {
		return nil, err
	}
	return &pluginv1.PersonData{Person: &pluginv1.PersonRef{Id: uid}, Key: key, ValueJson: value, Version: version}, nil
}

// PutPersonData implements sdkhost.PersonDataBackend.
func (b sdkPersonData) PutPersonData(ctx context.Context, q sdkhost.PeopleQuery, ref *pluginv1.PersonRef, key, valueJSON string, base int64) (*pluginv1.PersonData, error) {
	a, uid, err := b.person(q, ref)
	if err != nil {
		return nil, err
	}
	if p, _ := q.Caller.Identity.(*identity.Principal); p.DemoVisitor {
		return nil, status.Error(codes.PermissionDenied, "the demo account cannot change this")
	}
	schema, err := b.in.SDK.PersonDataSchema(q.PluginID, key)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if len(valueJSON) > personDataBytes {
		return nil, status.Errorf(codes.InvalidArgument, "a value has at most %d bytes", personDataBytes)
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(valueJSON))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil || dec.More() {
		return nil, status.Error(codes.InvalidArgument, "the value is not JSON")
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, status.Error(codes.InvalidArgument, "the value is a JSON object")
	}
	if err := schema.Validate(v); err != nil {
		return nil, status.Error(codes.InvalidArgument, "the value does not match the schema of the key")
	}
	if base < 0 {
		return nil, status.Error(codes.InvalidArgument, "base_version is 0 or a version")
	}
	var version int64
	if base == 0 {
		err = a.DB.QueryRow(ctx, `INSERT INTO plugin_person_data (plugin_id, user_id, name, value) VALUES ($1, $2, $3, $4::jsonb)
			ON CONFLICT DO NOTHING RETURNING version`, q.PluginID, uid, key, valueJSON).Scan(&version)
	} else {
		err = a.DB.QueryRow(ctx, `UPDATE plugin_person_data SET value = $4::jsonb, version = version + 1, updated_at = now()
			WHERE plugin_id = $1 AND user_id = $2 AND name = $3 AND version = $5 RETURNING version`, q.PluginID, uid, key, valueJSON, base).Scan(&version)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Error(codes.Aborted, "conflict: the value changed meanwhile; read it again")
	}
	if err != nil {
		return nil, err
	}
	return &pluginv1.PersonData{Person: &pluginv1.PersonRef{Id: uid}, Key: key, ValueJson: valueJSON, Version: version}, nil
}
