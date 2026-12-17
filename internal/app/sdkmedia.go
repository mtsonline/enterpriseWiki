package app

import (
	"context"
	"strconv"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkMedia answers the Media service of SDK plugins (capability media@1,
// grant media.read; plan-sdk-dateiansicht-technik.md): files of the media
// library for the person of the call, as that person may download them.
// A protected file only when the administration allowed it for the plugin
// (config.SDKPluginOptions.MediaProtected). Every read of a file is in the
// audit log. What the person may not see answers "not found".
type sdkMedia struct{ sdkContent }

// medium reads a medium for the call; withContent also its file.
func (b sdkMedia) medium(ctx context.Context, q sdkhost.ContentQuery, id int64, withContent bool) (*media.Medium, []byte, *App, context.Context, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok || a.Media == nil {
		return nil, nil, nil, nil, errNothing
	}
	c := b.in.Config.Get()
	protected := c.Plugins.SDKOptions[q.PluginID].MediaProtected
	m, data, err := a.Media.ForPlugin(ctx, id, protected, withContent, limits.Bytes(c, limits.SDKMediaReadMB))
	if err != nil {
		return nil, nil, nil, nil, contentError(err)
	}
	return m, data, a, ctx, nil
}

func (b sdkMedia) GetMedium(ctx context.Context, q sdkhost.ContentQuery, id int64) (*pluginv1.Medium, error) {
	m, _, _, _, err := b.medium(ctx, q, id, false)
	if err != nil {
		return nil, err
	}
	return &pluginv1.Medium{Ref: &pluginv1.ObjectRef{Kind: "medium", Id: strconv.FormatInt(m.ID, 10)}, Category: categoryRef(m.CategoryID),
		Name: m.Name, ContentType: m.Mime, Size: m.Size, Version: int64(m.Version), UpdatedAt: timestamppb.New(m.UpdatedAt), Download: !m.ViewOnly}, nil
}

func (b sdkMedia) ReadMedium(ctx context.Context, q sdkhost.ContentQuery, id int64) ([]byte, error) {
	m, data, a, ctx, err := b.medium(ctx, q, id, true)
	if err != nil {
		return nil, err
	}
	if err := audit.Log(ctx, a.DB, "plugin.media.read", "media", m.ID, nil, map[string]any{"plugin": q.PluginID, "version": m.Version}); err != nil {
		return nil, err
	}
	return data, nil
}
