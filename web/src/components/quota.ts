// The upload quota of an account (profile, administration of users).
import { humanSize } from '../core/api';
import { t } from '../core/i18n';
import type { Quota } from '../core/types';

/** quotaText says how much of an upload quota is used (bytes; limit 0: no limit) and where the limit comes from. */
export function quotaText(q: Quota): string {
  const source = t(`quota.source.${q.source}`);
  return q.limit_bytes > 0
    ? t('quota.used_of', { used: humanSize(q.used_bytes), limit: humanSize(q.limit_bytes), source })
    : t('quota.used_unlimited', { used: humanSize(q.used_bytes), source });
}
