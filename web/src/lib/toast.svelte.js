// Toast store (scaffold-owned baseline; FE-extra extends, keep the API).

export const toasts = $state(
  /**
   * @type {{ id: number, message: string, kind: 'info'|'success'|'error',
   *   action?: { label: string, run: () => void } }[]}
   */ ([]),
);

let seq = 0;

/**
 * Show a toast; auto-dismisses after `ms` (0 = sticky). Returns its id.
 * `action` renders an inline button (undo affordance); when present and `ms`
 * was left at its default, lifetime is bumped so the affordance is usable.
 * @param {string} message
 * @param {'info'|'success'|'error'} [kind]
 * @param {number} [ms]
 * @param {{ label: string, run: () => void }} [action]
 */
export function push(message, kind = 'info', ms = 4000, action) {
  const id = ++seq;
  if (action && ms === 4000) ms = 6000;
  toasts.push({ id, message, kind, ...(action ? { action } : {}) });
  if (ms > 0) setTimeout(() => dismiss(id), ms);
  return id;
}

export function dismiss(id) {
  const i = toasts.findIndex((t) => t.id === id);
  if (i >= 0) toasts.splice(i, 1);
}
