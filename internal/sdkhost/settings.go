//go:build linux

package sdkhost

import (
	"context"
	"errors"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// errNotRunning: the plugin has no running process to ask.
var errNotRunning = errors.New("the plugin is not running")

// ValidateSettings asks the plugin whether it can work with the settings
// (within the time of one call). A plugin that does not offer the check
// answers codes.Unimplemented.
func (p *Plugin) ValidateSettings(ctx context.Context, settingsJSON string) ([]*pluginv1.ErrorInfo, error) {
	client := p.Client()
	if client == nil {
		return nil, errNotRunning
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	res, err := client.ValidateSettings(ctx, &pluginv1.ValidateSettingsRequest{SettingsJson: settingsJSON})
	if err != nil {
		return nil, err
	}
	return res.GetProblems(), nil
}

// SettingsChanged tells the plugin its new settings.
func (p *Plugin) SettingsChanged(ctx context.Context, site, settingsJSON string) error {
	client := p.Client()
	if client == nil {
		return errNotRunning
	}
	ctx, cancel := context.WithTimeout(ctx, p.spec.Limits.CallTimeout)
	defer cancel()
	_, err := client.SettingsChanged(ctx, &pluginv1.SettingsChangedRequest{Site: site, SettingsJson: settingsJSON})
	return err
}
