// The types of plugins in the order of the administration; the same list
// as PluginKinds in internal/coreplugin (a Go test compares them), so no
// plugin falls out of the grouping.
export const KIND_ORDER = ['auth', 'mfa', 'signature', 'element', 'macro', 'workflow', 'menu', 'template', 'office', 'storage', 'search', 'notification', 'integration', 'general'];
