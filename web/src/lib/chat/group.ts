// Message model for the view layer: api.Message + transient client flags,
// plus consecutive-role grouping for the list renderer.

import type { Message } from '../api';

export interface UIMessage extends Message {
  /** Stable VIEW identity, set once at row creation (uid()) and never
   *  rewritten: the SSE `meta` event renames local ids → server ids mid
   *  stream, and keyed each blocks keyed on .id would tear down + remount
   *  the whole streaming turn (sticky blink, .rise replay, re-parse).
   *  group.ts / MessageList keys use `viewKey ?? id`; tree logic keeps .id. */
  viewKey?: string;
  /** assistant placeholder currently receiving SSE tokens */
  streaming?: boolean;
  /** stream was stopped by the user mid-generation */
  stopped?: boolean;
  /** user message not yet acknowledged by the `meta` SSE event */
  pending?: boolean;
  /** why THIS turn's web search failed (live stream only — see `sources`) */
  search_error?: string;
  /** stream wall-clock (ms) from placeholder to the `done` event; local to the
   *  session that streamed it — powers the tok/s readout in MessageRow */
  duration_ms?: number;
  /** stream wall-clock (ms) from the first reasoning delta to the first answer
   *  token; local to the session that streamed it — powers the "Thought for
   *  Xs" label; reloaded rows fall back to the plain "Thought" label */
  thinking_ms?: number;
}

export interface MsgGroup {
  key: string;
  role: Message['role'];
  items: UIMessage[];
}

let seq = 0;

/** Client-side temp id; server ids never start with "local-". */
export function uid(): string {
  seq += 1;
  return `local-${Date.now().toString(36)}-${seq}-${Math.random().toString(36).slice(2, 8)}`;
}

export function isLocalId(id: string): boolean {
  return !id || id.startsWith('local-');
}

/** Merge consecutive same-role messages into visual groups. Group keys take
 *  the FIRST item's viewKey (falls back to id) so a mid-stream `meta` id
 *  rewrite can never churn the keyed each in MessageList. */
export function groupMessages(list: UIMessage[]): MsgGroup[] {
  const groups: MsgGroup[] = [];
  for (const m of list) {
    const last = groups[groups.length - 1];
    if (last && last.role === m.role) last.items.push(m);
    else groups.push({ key: m.viewKey ?? m.id, role: m.role, items: [m] });
  }
  return groups;
}

/** Collapse threshold: messages longer than this get an expand control. */
export const COLLAPSE_CHARS = 3200;
export const COLLAPSE_MAX_PX = 448; // 28rem
