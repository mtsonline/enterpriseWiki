// Moments in the reader's time zone, for inputs of the type datetime-local.

/** localInput is a moment (RFC 3339) as the value of a datetime-local input, in the reader's time zone; "" for no valid moment. */
export function localInput(moment: string): string {
  const d = new Date(moment);
  if (Number.isNaN(d.getTime())) return '';
  const two = (x: number) => String(x).padStart(2, '0');
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}T${two(d.getHours())}:${two(d.getMinutes())}`;
}
