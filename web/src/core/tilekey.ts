// The key of a tile of an SDK plugin in its block id on the dashboard
// ("core.dash.plugin/<key>", web/src/views/pluginPages.ts). A key may hold
// a-z, 0-9, "_" and "-", at most 40 characters (the placements of the
// server check the same).

/**
 * The key of a tile in its block id: the plugin id with "_" for "." (plugin
 * ids hold no "_"), "__" and the view (no "_" either), so it reads back
 * unambiguously; ids longer than a key may be (40) get "x" and a hash
 * (FNV-1a, 64 bits) of plugin and view instead.
 */
export function tileKey(plugin: string, view: string): string {
  const plain = `${plugin.replace(/\./g, '_')}__${view}`;
  if (plain.length <= 40) return plain;
  let x = 0xcbf29ce484222325n;
  for (const b of new TextEncoder().encode(`${plugin}/${view}`)) x = BigInt.asUintN(64, (x ^ BigInt(b)) * 0x100000001b3n);
  return `x${x.toString(16).padStart(16, '0')}`;
}
