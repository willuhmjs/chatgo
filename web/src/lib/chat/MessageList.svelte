<script lang="ts">
  // Message scroll area. Sticky-bottom auto-follows the stream; any real
  // user scroll-up (wheel / touch / PageUp) releases it and shows a floating
  // circular "jump to latest" button with an unseen-count dot. Rows use
  // rows use content-visibility:auto instead of a virtualizer (no dependency
  // per contract stack). Layout per Open WebUI paradigm: 24px rhythm, each
  // assistant row carries its own avatar + model-name label (passed down as
  // `name`), fade+rise 200ms for appended rows only (never on initial load).
  import type { UIMessage } from '$lib/chat/group';
  import { groupMessages, type MsgGroup } from '$lib/chat/group';
  import type { RatingsMap } from '$lib/chat-features-api';
  import { findModel } from './state.svelte.js';
  import MessageRow from './MessageRow.svelte';
  import ArrowDown from 'lucide-svelte/icons/arrow-down';

  let {
    messages,
    versionInfo,
    busy = false,
    ratings,
    wordmark = 'ChatGo',
    onretry,
    oncontinue,
    oncompare,
    onedit,
    onrate,
    onratecomment,
    onfork,
    onversion,
  }: {
    messages: UIMessage[];
    /** id → version slot of the message among its (parent, role) siblings
     *  (computed from the FULL branch tree by the owner of that state) */
    versionInfo?: Map<string, { i: number; n: number; ids: string[] }>;
    busy?: boolean;
    ratings?: RatingsMap;
    wordmark?: string;
    onretry?: (m: UIMessage) => void;
    oncontinue?: (m: UIMessage) => void;
    /** compare: re-answer this assistant's user turn with another model */
    oncompare?: (m: UIMessage, ref: { provider_id: string; model_id: string }) => void;
    onedit?: (m: UIMessage, content: string) => void;
    onrate?: (m: UIMessage, value: 1 | -1) => void;
    onratecomment?: (m: UIMessage, comment: string) => void;
    onfork?: (m: UIMessage) => void;
    onversion?: (m: UIMessage, dir: -1 | 1) => void;
  } = $props();

  /** Per-row model label: stamped producing model when known (compare turns
   *  carry their own), else the chat-level wordmark. */
  const nameFor = (m: UIMessage): string =>
    (m.provider_id && findModel(m.provider_id, m.model_id ?? '')?.display) || wordmark;

  const versionsOf = (m: UIMessage): { i: number; n: number } | null => {
    const v = versionInfo?.get(m.id);
    return v && v.n > 1 ? { i: v.i, n: v.n } : null;
  };

  const groups = $derived(groupMessages(messages));

  // ---------- conversation turns: every user group starts a turn, following
  // assistant/system groups join it — so the user bubble can be position:
  // sticky INSIDE its tall turn container (OWUI-style: your question pins to
  // the top while its long answer scrolls, then the NEXT turn pushes it off).
  // A day change mid-turn opens a fresh turn so the separator rides along. ---
  interface Turn {
    key: string;
    date: string;
    user: MsgGroup | null;
    rest: MsgGroup[];
  }
  function dayLabel(ts: number): string {
    const d = new Date(ts * 1000);
    const now = new Date();
    const midnight = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
    const days = Math.round((midnight(now) - midnight(d)) / 86_400_000);
    if (days <= 0) return 'Today';
    if (days === 1) return 'Yesterday';
    const opts: Intl.DateTimeFormatOptions =
      days < 7 ? { weekday: 'long' } : { month: 'short', day: 'numeric' };
    if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
    return new Intl.DateTimeFormat(undefined, opts).format(d);
  }
  const turns = $derived.by((): Turn[] => {
    const out: Turn[] = [];
    let prevDay = '';
    for (const g of groups) {
      const ts = g.items[0]?.created_at ?? 0;
      const day = ts ? new Date(ts * 1000).toDateString() : '';
      const newDay = !!day && day !== prevDay;
      if (newDay) prevDay = day;
      const cur = out[out.length - 1];
      if (g.role === 'user' || !cur || newDay) {
        out.push({
          key: 't-' + g.key,
          date: newDay ? dayLabel(ts) : '',
          user: g.role === 'user' ? g : null,
          rest: g.role === 'user' ? [] : [g],
        });
      } else {
        cur.rest.push(g);
      }
    }
    return out;
  });

  // ---------- one open inline editor, moved by the ↑/↓ "edit message" walk
  // (Composer dispatches `chatgo:edit-message` {direction} on the window when
  // the composer is empty; see docs/FE-CHAT-UI.md "regenerate semantics") ----
  let editingId = $state<string | null>(null);
  const userMsgs = $derived(messages.filter((m) => m.role === 'user'));

  function closeEditor(): void {
    editingId = null;
    // editor gone — hand focus back to the composer (Esc/Save leave focus
    // nowhere otherwise, and the next ↑ would need a click first)
    window.dispatchEvent(new CustomEvent('chatgo:focus-composer'));
  }

  function stepEdit(dir: number): void {
    if (busy) return; // never open/move an editor mid-stream
    const list = userMsgs;
    if (!list.length) return; // no user messages → no-op
    const cur = list.findIndex((m) => m.id === editingId);
    if (cur < 0) {
      // nothing open: ↑ opens the LAST user message; ↓ is a no-op
      if (dir < 0) editingId = list[list.length - 1].id;
      return;
    }
    const next = cur + dir;
    if (next < 0 || next >= list.length) return; // edges keep the editor put
    editingId = list[next].id;
  }

  $effect(() => {
    const onEditMsg = (e: Event) => {
      const d = (e as CustomEvent<{ direction?: number }>).detail;
      stepEdit((d?.direction ?? -1) < 0 ? -1 : 1);
    };
    window.addEventListener('chatgo:edit-message', onEditMsg);
    return () => window.removeEventListener('chatgo:edit-message', onEditMsg);
  });

  // The Composer's armed-Esc gesture asks for the last user prompt (its
  // textarea starts empty). CustomEvent dispatch is synchronous, so mutating
  // the request detail here answers the composer inline — ChatView owns the
  // messages array (outside these walls) and state.svelte.js has no messages
  // export, so this bus round-trip is the in-walls plumbing.
  $effect(() => {
    const onLastUserReq = (e: Event) => {
      const d = (e as CustomEvent<{ content: string; found: boolean }>).detail;
      const last = userMsgs[userMsgs.length - 1];
      if (last?.content) {
        d.content = last.content;
        d.found = true;
      }
    };
    window.addEventListener('chatgo:last-user-request', onLastUserReq);
    return () => window.removeEventListener('chatgo:last-user-request', onLastUserReq);
  });

  // the edited message can vanish under us (regenerate tail-drop) — drop the
  // dangling id so the next ↑ opens the new last user message cleanly
  $effect(() => {
    if (editingId && !messages.some((m) => m.id === editingId)) editingId = null;
  });

  // Ids present when this list mounts (initial load) — those rows must NOT
  // animate; everything appended afterwards gets the rise-in. Capturing the
  // initial value is the whole point, so the reactive ref is one-shot.
  // Keys on viewKey (stable across the meta id rewrite), same as the each.
  // svelte-ignore state_referenced_locally
  const baseline = new Set(messages.map((m) => m.viewKey ?? m.id));
  const riseClass = (m: UIMessage): string => (baseline.has(m.viewKey ?? m.id) ? '' : 'rise');

  let el = $state<HTMLElement | null>(null);
  let stick = $state(true);
  let unseen = $state(0);

  function nearBottom(): boolean {
    return !!el && el.scrollHeight - el.scrollTop - el.clientHeight < 64;
  }

  function onScroll(): void {
    // only ever re-attach at the bottom; user-scroll-away is detected from
    // input events below, so programmatic autoscroll can never un-stick us
    if (nearBottom()) {
      stick = true;
      unseen = 0;
    }
  }
  function releaseFromWheel(e: WheelEvent): void {
    // wheel up = user intent, even while still within the bottom threshold
    if (e.deltaY < 0) stick = false;
  }
  function releaseFromTouch(): void {
    stick = false; // onScroll re-attaches as soon as they hit bottom again
  }
  function releaseFromKey(e: KeyboardEvent): void {
    if (e.key === 'PageUp' || e.key === 'Home') stick = false;
  }

  // ---------- autoscroll (rAF + settle so content-visibility rows that
  // resolve their real heights right after we jump still keep us pinned) ----
  let settleLeft = 0;
  let scheduled = false;
  function scheduleScroll(iterations = 1): void {
    settleLeft = Math.max(settleLeft, iterations);
    if (scheduled) return;
    scheduled = true;
    requestAnimationFrame(() => {
      scheduled = false;
      if (!stick || !el) {
        settleLeft = 0;
        return;
      }
      el.scrollTop = el.scrollHeight;
      if (settleLeft > 1) {
        settleLeft -= 1;
        scheduleScroll(1);
      } else {
        settleLeft = 0;
      }
    });
  }

  // new messages while scrolled away → count them on the button dot
  let prevLen = 0;
  $effect(() => {
    const n = messages.length;
    if (n > prevLen && !stick) unseen += n - prevLen;
    if (n > prevLen) scheduleScroll(10);
    prevLen = n;
  });

  // token flushes grow the tail content → follow along
  $effect(() => {
    void messages[messages.length - 1]?.content?.length;
    scheduleScroll(1);
  });

  function scrollToLatest(): void {
    stick = true;
    unseen = 0;
    el?.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
  }
</script>

<!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
<div
  bind:this={el}
  class="relative min-h-0 flex-1 overflow-y-auto overscroll-contain"
  role="log"
  aria-label="Messages"
  aria-live="polite"
  onscroll={onScroll}
  onwheel={releaseFromWheel}
  ontouchmove={releaseFromTouch}
  onkeydown={releaseFromKey}
>
  <div class="mx-auto flex w-full max-w-[48rem] flex-col gap-6 px-4 pb-8 pt-3">
    {#each turns as t (t.key)}
      <section class="turn flex min-w-0 flex-col gap-6">
        {#if t.date}
          <div class="daysep"><span>{t.date}</span></div>
        {/if}
        {#if t.user}
          <div class="pin flex min-w-0 flex-col items-end gap-2.5">
            <!-- keyed on viewKey ?? id: the SSE meta id rewrite must never
                 tear down a streaming turn (remount = sticky blink + .rise) -->
            {#each t.user.items as m (m.viewKey ?? m.id)}
              <!-- w-full: without it this wrapper shrink-wraps to the bubble's
                   own max-content, and .bubble's max-width:92% then resolves
                   against the text's own width — clipping 8% and forcing a
                   wrap one word early. -->
              <div class="w-full min-w-0 max-w-full {riseClass(m)}">
                <MessageRow
                  message={m}
                  {busy}
                  editing={editingId === m.id}
                  rating={ratings?.[m.id] ?? null}
                  versions={versionsOf(m)}
                  {onretry}
                  {oncontinue}
                  {onedit}
                  oneditopen={(msg) => (editingId = msg.id)}
                  oneditclose={closeEditor}
                  {onrate}
                  {onratecomment}
                  {onfork}
                  {onversion}
                />
              </div>
            {/each}
          </div>
        {/if}
        {#each t.rest as g (g.key)}
          <div class="flex min-w-0 flex-col gap-5">
            {#each g.items as m (m.viewKey ?? m.id)}
              <div class="flex min-w-0 flex-col {riseClass(m)}">
                <MessageRow
                  message={m}
                  {busy}
                  name={nameFor(m)}
                  rating={ratings?.[m.id] ?? null}
                  versions={versionsOf(m)}
                  {onretry}
                  {oncontinue}
                  {oncompare}
                  {onedit}
                  {onrate}
                  {onratecomment}
                  {onfork}
                  {onversion}
                />
              </div>
            {/each}
          </div>
        {/each}
      </section>
    {/each}
  </div>

  {#if !stick}
    <div class="sticky bottom-4 z-10 flex justify-center" aria-live="polite">
      <button
        type="button"
        class="jump"
        title="Jump to latest"
        aria-label={unseen > 0 ? `Jump to latest (${unseen} new)` : 'Jump to latest'}
        onclick={scrollToLatest}
      >
        <ArrowDown size={16} />
        {#if unseen > 0}
          <span class="count" aria-hidden="true">{unseen > 9 ? '9+' : unseen}</span>
        {/if}
      </button>
    </div>
  {/if}
</div>

<style>
  /* OWUI-style: the user bubble pins to the top of the scroll area while its
     answer scrolls past; released when the next turn climbs up underneath.
     --bg keeps it opaque over content sliding below. */
  .pin {
    position: sticky;
    top: 0;
    z-index: 10;
    padding-top: 6px;
    background: var(--bg, #212121);
  }

  /* date separator: quiet centered label between conversation days */
  .daysep {
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 2px 0 0;
  }
  .daysep span {
    font-size: 0.6875rem;
    font-weight: 500;
    letter-spacing: 0.02em;
    color: var(--muted, #a8a8a8);
    background: var(--panel, #2f2f2f);
    border-radius: 999px;
    padding: 0.15rem 0.6rem;
  }

  /* appended rows fade + rise 200ms; initial load never animates (§9) */
  .rise {
    animation: row-rise 200ms ease-out both;
  }
  @keyframes row-rise {
    from {
      opacity: 0;
      transform: translateY(6px);
    }
    to {
      opacity: 1;
      transform: none;
    }
  }

  /* floating white circular ↓ with unseen-count dot (§5) */
  .jump {
    position: relative;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 2.125rem;
    height: 2.125rem;
    border-radius: 999px;
    border: 0;
    background: var(--accent, #ffffff);
    color: var(--accent-fg, #0d0d0d);
    box-shadow: var(--shadow-menu, 0 8px 28px rgb(0 0 0 / 0.45));
    cursor: pointer;
    animation: jump-in 150ms ease-out both;
  }
  .count {
    position: absolute;
    top: -3px;
    right: -3px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    min-width: 15px;
    height: 15px;
    padding: 0 3px;
    border-radius: 999px;
    background: rgb(0 0 0 / 0.85);
    /* fixed black pill in BOTH themes — --accent is near-black in light */
    color: #fff;
    font-size: 10px;
    font-weight: 600;
    font-variant-numeric: tabular-nums;
    line-height: 1;
  }
  @keyframes jump-in {
    from {
      opacity: 0;
      transform: translateY(4px);
    }
    to {
      opacity: 1;
      transform: none;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .rise,
    .jump {
      animation: none;
    }
  }
</style>
