// The path of an action of an SDK plugin's view: the {name} segments are
// filled from the params of the button or form that names it. The server
// checked those params with the tree (internal/uitree); the browser checks
// again, because a script of a view of way 2 calls actions with values of
// its own.

/**
 * A value that fills a {name} segment of an action's path: a string or
 * number that stays exactly one segment (as the server checks the params
 * of a tree, internal/uitree PathValueOK).
 */
export function pathValueOK(v: unknown): boolean {
  const s = typeof v === 'number' && Number.isFinite(v) ? String(v) : typeof v === 'string' ? v : '';
  return s !== '' && s !== '.' && s !== '..' && [...s].length <= 200 && !/[/?#%\\\u0000-\u001f\u007f-\u009f]/.test(s);
}

/**
 * The path of an action below the plugin with every {name} segment filled
 * from the body (those values leave the body); throws if one is missing or
 * not one segment.
 */
export function actionPath(path: string, body: Record<string, unknown>): { path: string; body: Record<string, unknown> } {
  const rest = { ...body };
  const filled = path.split('/').map((seg) => {
    const m = /^\{([^}]+)\}$/.exec(seg);
    if (!m) return seg;
    const v = rest[m[1]];
    if (!pathValueOK(v)) throw new Error(`the value for ${m[1]} is not one segment`);
    delete rest[m[1]];
    return encodeURIComponent(String(v));
  });
  return { path: filled.join('/'), body: rest };
}
