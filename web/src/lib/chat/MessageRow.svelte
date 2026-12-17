<script lang="ts">
  // One message row (Open WebUI paradigm). User: right-aligned neutral bubble
  // (rounded-3xl with a flattened bottom-right corner, max 75%) with copy +
  // inline edit (edit → regenerate path; see docs/FE-CHAT-UI.md "regenerate
  // semantics"). Assistant: avatar + model-name label above plain full-width
  // markdown text — no bubble — quiet sources chips, error line + Retry pill,
  // and an action bar BELOW the text that fades in on row hover/focus.
  import { tick } from 'svelte';
  import type { UIMessage } from '$lib/chat/group';
  import { COLLAPSE_CHARS, COLLAPSE_MAX_PX, isLocalId } from '$lib/chat/group';
  import type { Rating } from '$lib/chat-features-api';
  import Markdown from './Markdown.svelte';
  import Avatar from '$lib/ui/Avatar.svelte';
  import IconButton from './ui/IconButton.svelte';
  import Copy from 'lucide-svelte/icons/copy';
  import RefreshCw from 'lucide-svelte/icons/refresh-cw';
  import Pencil from 'lucide-svelte/icons/pencil';
  import Volume2 from 'lucide-svelte/icons/volume-2';
  import VolumeX from 'lucide-svelte/icons/volume-x';
  import TriangleAlert from 'lucide-svelte/icons/triangle-alert';
import Globe from 'lucide-svelte/icons/globe';
  import Brain from 'lucide-svelte/icons/brain';
  import LinkIcon from 'lucide-svelte/icons/link';
  import ChevronDown from 'lucide-svelte/icons/chevron-down';
  import ChevronLeft from 'lucide-svelte/icons/chevron-left';
  import ChevronRight from 'lucide-svelte/icons/chevron-right';
  import ThumbsUp from 'lucide-svelte/icons/thumbs-up';
  import ThumbsDown from 'lucide-svelte/icons/thumbs-down';
  import GitBranch from 'lucide-svelte/icons/git-branch';
  import GitCompare from 'lucide-svelte/icons/git-compare';
  import Check from 'lucide-svelte/icons/check';
  import TextCursorInput from 'lucide-svelte/icons/text-cursor-input';
  import { copyText, domainOf, fmtClock, fmtDateTime } from '$lib/chatview-api';
  import { safeHref } from '$lib/safe-url';
  import {
    speechSupported,
    speech,
    toggleSpeak,
    models,
    modelsByProvider,
    modelKey,
  } from '$lib/chat/state.svelte.js';
  import { push as toast } from '$lib/toast.svelte.js';

  let {
    message,
    busy = false,
    rating = null,
    editing = false,
    versions = null,
    name = 'ChatGo',
    onretry,
    onedit,
    oneditopen,
    oneditclose,
    onrate,
    onratecomment,
    onfork,
    onversion,
    oncontinue,
    oncompare,
  }: {
    message: UIMessage;
    busy?: boolean;
    rating?: Rating | null;
    /** Controlled by MessageList so at most one row editor is open at a
        time and the ↑/↓ "edit last message" walk can move it between rows. */
    editing?: boolean;
    /** branch pager slot (i = 0-based position among sibling versions) */
    versions?: { i: number; n: number } | null;
    /** assistant label shown above the text (model display name) */
    name?: string;
    onretry?: (m: UIMessage) => void;
    onedit?: (m: UIMessage, content: string) => void;
    oneditopen?: (m: UIMessage) => void;
    oneditclose?: () => void;
    onrate?: (m: UIMessage, value: 1 | -1) => void;
    onratecomment?: (m: UIMessage, comment: string) => void;
    onfork?: (m: UIMessage) => void;
    onversion?: (m: UIMessage, dir: -1 | 1) => void;
    /** continue an assistant answer (OWUI "Continue Response") */
    oncontinue?: (m: UIMessage) => void;
    /** compare: re-answer this turn's user message with another model */
    oncompare?: (m: UIMessage, ref: { provider_id: string; model_id: string }) => void;
  } = $props();

  let editText = $state('');
  let editTa = $state<HTMLTextAreaElement | null>(null);
  let expanded = $state(false);
  let sourcesOpen = $state(false);

  // Editor is parent-controlled: (re)load the message into the draft each
  // time this row's editor opens, then focus with the caret at the end.
  $effect(() => {
    if (editing) editText = message.content ?? '';
  });
  $effect(() => {
    if (!editing) return;
    void tick().then(() => {
      editTa?.focus();
      editTa?.setSelectionRange(editText.length, editText.length);
    });
  });

  // 👍/👎 + comment popover (FE-CHATTER wave 2); server ids only
  const rateable = $derived(!!onrate && !isLocalId(message.id));
  const forkable = $derived(!!onfork && !isLocalId(message.id));
  const isKbSource = (url: string): boolean => url.startsWith('kb://');
  let commentOpen = $state(false);
  let commentText = $state('');
  let commentTa = $state<HTMLTextAreaElement | null>(null);

  $effect(() => {
    if (commentOpen) void tick().then(() => commentTa?.focus());
  });

  // Compare menu (OWUI compare-within-chat): pick another synced model and the
  // turn's user message is answered again as a sibling version produced by it.
  // Needs a persisted row with a user parent + a second model to compare with.
  let compareOpen = $state(false);
  let compareWrap = $state<HTMLElement | null>(null);
  const comparable = $derived(
    !!oncompare && !isLocalId(message.id) && !!message.parent_id && models.items.length > 1,
  );
  $effect(() => {
    if (!compareOpen) return;
    const onDocDown = (e: Event) => {
      if (!compareWrap?.contains(e.target as Node)) compareOpen = false;
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        compareOpen = false;
      }
    };
    window.addEventListener('mousedown', onDocDown);
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('mousedown', onDocDown);
      window.removeEventListener('keydown', onKey);
    };
  });

  function rateUp(): void {    commentOpen = false;
    onrate?.(message, 1);
  }
  function rateDown(): void {
    const firstClick = rating?.value !== -1;
    onrate?.(message, -1);
    if (firstClick) {
      commentText = rating?.comment ?? '';
      commentOpen = true;
    } else {
      commentOpen = false; // second click cleared the rating — close too
    }
  }
  function saveComment(): void {
    const t = commentText.trim().slice(0, 300);
    commentOpen = false;
    if (t) onratecomment?.(message, t);
  }

  const collapsible = $derived(
    !message.streaming && (message.content?.length ?? 0) > COLLAPSE_CHARS,
  );
  const collapsed = $derived(collapsible && !expanded);
  const speaking = $derived(speech.id === message.id && !!message.id);
  // reasoning trace captured for this turn ('' unless the model streamed one):
  // shown in a collapsible block instead of being hidden — expanded live while
  // the trace streams, then folded into a "Thought for Xs" pill the user can
  // reopen. thinkingToggled is the click override; until it exists the block
  // follows the stream (open while reasoning, closed once the answer starts).
  const trace = $derived(message.thinking ?? '');
  const reasoningLive = $derived(!!message.streaming && !!trace && !message.content);
  let thinkingToggled = $state<boolean | null>(null);
  const thinkingOpen = $derived(thinkingToggled ?? reasoningLive);
  const thoughtLabel = $derived(
    reasoningLive
      ? 'Thinking…'
      : message.thinking_ms
        ? `Thought for ${Math.max(1, Math.round(message.thinking_ms / 1000))}s`
        : 'Thought',
  );
  // pre-first-token "thinking" beat: placeholder row with no content yet and
  // no reasoning trace to show (the live Thinking block replaces the dots)
  const thinking = $derived(
    !!message.streaming && !message.content && !message.error && !trace,
  );

  // tokens/sec from the locally-timed stream (duration_ms never survives a
  // reload — reloaded rows fall back to the plain count, OWUI does the same)
  const tps = $derived(
    message.duration_ms && message.tokens_out
      ? message.tokens_out / (message.duration_ms / 1000)
      : 0,
  );
  const tokTitle = $derived(
    `${message.tokens_in ?? 0} prompt → ${message.tokens_out ?? 0} completion tokens` +
      (message.duration_ms ? ` · ${(message.duration_ms / 1000).toFixed(1)}s` : ''),
  );

  function doCopy(): void {
    void copyText(message.content ?? '').then((ok) =>
      toast(ok ? 'Copied to clipboard' : 'Copy failed', ok ? 'success' : 'error', 2000),
    );
  }

  // OWUI "copy on select": finishing a text selection INSIDE this answer
  // copies it — no hover-button round trip. Guards: settled rows only, the
  // selection must start and end within this row's content, and it must be a
  // deliberate multi-character drag (clicks and accidental 1-px drags don't
  // clobber the clipboard).
  let contentBox = $state<HTMLDivElement | null>(null);
  function maybeCopyOnSelect(e: MouseEvent): void {
    if (message.streaming || e.button !== 0) return;
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) return;
    const text = sel.toString();
    if (text.length < 2 || text.length > 20000) return;
    const range = sel.getRangeAt(0);
    if (!contentBox?.contains(range.commonAncestorContainer)) return;
    void copyText(text).then((ok) => {
      if (ok) toast('Copied', 'success', 1500);
    });
  }

  // A stop before the first token used to persist an empty "stream canceled"
  // row; the server now skips those, but old rows still carry it — render a
  // quiet "stopped" note instead of a scary failed-generation banner.
  const canceledEmpty = $derived(
    !!message.error &&
      message.error.toLowerCase().includes('cancel') &&
      !(message.content ?? '').trim(),
  );
  function startEdit(): void {
    if (oneditopen) oneditopen(message);
  }
  function cancelEdit(): void {
    oneditclose?.();
  }
  function saveEdit(): void {
    const t = editText.trim();
    oneditclose?.();
    // Same text is a legitimate "ask again": branches a fresh sibling turn
    // and regenerates — that's how re-runs work without touching the content.
    if (t) onedit?.(message, t);
  }

  // ‹ n/m › branch pager (Open WebUI style). Only shown when this message has
  // sibling versions; pages the chat's active branch to prev/next.
  const canPrev = $derived(!!versions && versions.i > 0);
  const canNext = $derived(!!versions && versions.i < versions.n - 1);
  function pager(dir: -1 | 1): void {
    onversion?.(message, dir);
  }
</script>

{#snippet pagerUI()}
  {#if versions && versions.n > 1}
    <div class="pager" role="group" aria-label="Response version">
      <IconButton title="Previous version" disabled={!canPrev || busy} onclick={() => pager(-1)}>
        <ChevronLeft size={15} />
      </IconButton>
      <span class="pagerlabel" aria-live="polite">{versions.i + 1}/{versions.n}</span>
      <IconButton title="Next version" disabled={!canNext || busy} onclick={() => pager(1)}>
        <ChevronRight size={15} />
      </IconButton>
    </div>
  {/if}
{/snippet}

{#if message.role === 'user'}
  <div class="msg-row group relative flex flex-col items-end gap-1" role="article" aria-label="Your message">
    {#if editing}
      <div class="flex w-full max-w-[92%] flex-col gap-2">
        <textarea
          class="editbox"
          rows="3"
          bind:this={editTa}
          bind:value={editText}
          aria-label="Edit message"
          onkeydown={(e) => {
            if (e.key === 'Escape') {
              e.stopPropagation();
              cancelEdit();
            } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
              e.preventDefault();
              saveEdit();
            } else if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
              // Hand the ↑/↓ "edit previous/next message" walk to MessageList
              // when the caret sits on the first/last line — inside a taller
              // draft the arrows still move the caret.
              const up = e.key === 'ArrowUp';
              const t = e.currentTarget;
              const edge = up
                ? !t.value.slice(0, t.selectionStart).includes('\n')
                : !t.value.slice(t.selectionEnd).includes('\n');
              if (edge && !e.isComposing && !e.metaKey && !e.ctrlKey && !e.altKey) {
                e.preventDefault();
                window.dispatchEvent(
                  new CustomEvent('chatgo:edit-message', { detail: { direction: up ? -1 : 1 } }),
                );
              }
            }
          }}></textarea>
        <div class="flex items-center gap-2 text-xs">
          <button
            class="rounded-full px-3.5 py-1.5 font-medium disabled:opacity-40"
            style="background:var(--accent); color:var(--accent-fg, #0d0d0d)"
            disabled={!editText.trim() || busy}
            onclick={saveEdit}>Save &amp; resend</button
          >
          <button class="rounded-full px-2.5 py-1.5 disabled:opacity-40" style="color:var(--muted)" onclick={cancelEdit}>
            Cancel
          </button>
          <span class="ml-auto opacity-70">Resends this turn and regenerates the rest</span>
        </div>
      </div>
    {:else}
      <!-- OWUI parity: double-click the bubble to edit in place (the hover
           bar's edit button stays the keyboard path). -->
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div class="bubble" class:pending={message.pending} ondblclick={() => !busy && startEdit()}>
        <div class="whitespace-pre-wrap">{message.content}</div>
      </div>
    {/if}
    {#if !editing}
      <div class="flex items-center gap-1 pr-1">
        {@render pagerUI()}
        <time class="timechip" title={fmtDateTime(message.created_at)}>{fmtClock(message.created_at)}</time>
        <div class="hoverbar">
          <IconButton title="Copy" onclick={doCopy}><Copy size={15} /></IconButton>
          {#if !busy}
            <IconButton title="Edit &amp; resend" onclick={startEdit}><Pencil size={15} /></IconButton>
          {/if}
        </div>
      </div>
    {/if}
  </div>
{:else if message.role === 'system'}
  <div class="msg-row mx-auto max-w-[85%] rounded-lg px-3 py-1.5 text-center text-xs" style="color:var(--muted); background:var(--panel)">
    {message.content}
  </div>
{:else}
  <div class="msg-row group relative flex gap-2.5" role="article" aria-label="Assistant message">
    <div class="mt-px shrink-0">
      <Avatar name={name} size={28} />
    </div>
    <div class="min-w-0 flex-1">
      <p class="who" title={name}>{name}</p>

      {#if trace}
        <div class="thinkbox" class:live={reasoningLive}>
          <button
            type="button"
            class="thinkhead"
            onclick={() => (thinkingToggled = !thinkingOpen)}
            aria-expanded={thinkingOpen}
          >
            <Brain size={12} style="flex:none" />
            <span>{thoughtLabel}</span>
            <ChevronDown size={12} style={thinkingOpen ? 'transform: rotate(180deg)' : ''} class="transition-transform" />
          </button>
          {#if thinkingOpen}
            <div class="thinkbody">{trace}</div>
          {/if}
        </div>
      {/if}

      {#if thinking}
        <div class="thinking" role="status" aria-label="Waiting for the model">
          <span></span><span></span><span></span>
        </div>
      {:else}
        <!-- copy-on-select convenience; the copy button stays the a11y path -->
        <!-- svelte-ignore a11y_no_static_element_interactions -->
        <div
          class="relative"
          class:clamped={collapsed}
          style={collapsed ? `max-height:${COLLAPSE_MAX_PX}px` : ''}
          bind:this={contentBox}
          onmouseup={maybeCopyOnSelect}
        >
          <Markdown src={message.content ?? ''} streaming={!!message.streaming} />
          {#if message.streaming && message.content}
            <span class="caret" aria-hidden="true"></span>
          {/if}
          {#if collapsed}
            <div class="clampfade"></div>
          {/if}
        </div>
      {/if}
      {#if collapsible}
        <button
          class="mt-1 text-xs font-medium"
          style="color:var(--text)"
          onclick={() => (expanded = !expanded)}
        >
          {expanded ? 'Collapse' : 'Expand'}
        </button>
      {/if}

      {#if message.stopped}
        <p class="mt-1 text-xs" style="color:var(--muted)">Generation stopped.</p>
      {:else if canceledEmpty}
        <p class="mt-1 text-xs" style="color:var(--muted)">Generation stopped.</p>
      {:else if message.error}
        <div class="errline" role="alert">
          <TriangleAlert size={14} style="color:var(--danger); flex:none" />
          <span class="min-w-0 flex-1 text-xs" style="color:var(--muted)">
            <span style="color:var(--text)">Generation failed.</span> {message.error}
          </span>
          <button type="button" class="retrypill" disabled={busy} onclick={() => onretry?.(message)}>
            <RefreshCw size={11} /> Retry
          </button>
        </div>
      {/if}

      {#if message.search_error}
        <!-- web search ran for this turn and FAILED (OWUI shows this as a
             status line; here it persists under the answer): the reply has
             no web context, and the reason + fix is right here -->
        <div class="searchwarn" role="status">
          <Globe size={13} style="flex:none; color:var(--danger)" />
          <span class="min-w-0 flex-1">
            <span style="color:var(--text)">Web search failed</span> — this answer has no web context.
            <span class="searchwarn-detail">{message.search_error.replace(/^search:\s*/, '')}</span>
          </span>
        </div>
      {/if}

      {#if message.sources?.length}
        <div class="mt-2.5">
          <button type="button" class="sourcespill" onclick={() => (sourcesOpen = !sourcesOpen)} aria-expanded={sourcesOpen}>
            <LinkIcon size={12} />
            Sources · {message.sources.length}
            <ChevronDown size={12} style={sourcesOpen ? 'transform: rotate(180deg)' : ''} class="transition-transform" />
          </button>
          {#if sourcesOpen}
            <div class="mt-1.5 flex flex-wrap gap-1.5">
              {#each message.sources as s, i (s.url + i)}
                {#if isKbSource(s.url)}
                  <!-- kb:// refs have no public URL — quiet non-clickable chip -->
                  <span class="chip" title={s.title || s.url}>
                    <span class="chipidx">[{i + 1}]</span>
                    <span class="truncate">{s.title || s.url}</span>
                  </span>
                {:else}
                  <a
                    class="chip"
                    href={safeHref(s.url)}
                    target="_blank"
                    rel="noopener noreferrer"
                    title={s.title || s.url}
                  >
                    <span class="chipidx">[{i + 1}]</span>
                    <span class="truncate">{domainOf(s.url)}</span>
                  </a>
                {/if}
              {/each}
            </div>
          {/if}
        </div>
      {/if}

      {#if !message.streaming}
        <!-- hover action bar BELOW the text: pager · copy · regenerate · read-aloud (§5) -->
        <div class="acts" class:rated={!!rating || commentOpen || compareOpen}>
          {@render pagerUI()}
          <IconButton title="Copy" onclick={doCopy}><Copy size={15} /></IconButton>
          {#if !busy}
            <IconButton title="Retry (regenerate)" onclick={() => onretry?.(message)}>
              <RefreshCw size={15} />
            </IconButton>
            {#if oncontinue && message.parent_id && !isLocalId(message.id)}
              <IconButton title="Continue response" onclick={() => oncontinue?.(message)}>
                <TextCursorInput size={15} />
              </IconButton>
            {/if}
          {/if}
          {#if comparable && !busy}
            <span class="cmpme" bind:this={compareWrap}>
              <IconButton title="Compare with another model" active={compareOpen} onclick={() => (compareOpen = !compareOpen)}>
                <GitCompare size={15} />
              </IconButton>
              {#if compareOpen}
                <div class="comparepop" role="dialog" aria-label="Answer this turn with another model">
                  <p class="cmphead">Answer this turn with…</p>
                  <div class="cmpscroll">
                    {#each modelsByProvider() as g (g.id)}
                      <p class="cmpprov">{g.label}</p>
                      {#each g.models as mm (modelKey(mm))}
                        <button
                          type="button"
                          class="cmpitem"
                          onclick={() => {
                            compareOpen = false;
                            oncompare?.(message, { provider_id: mm.provider_id, model_id: mm.model_id });
                          }}
                        >
                          <span class="min-w-0 flex-1 truncate">{mm.display || mm.model_id}</span>
                          {#if mm.provider_id === message.provider_id && mm.model_id === message.model_id}
                            <Check size={13} style="color:var(--acc, var(--accent))" />
                          {/if}
                        </button>
                      {/each}
                    {/each}
                  </div>
                </div>
              {/if}
            </span>
          {/if}
          {#if speechSupported}
            <IconButton title={speaking ? 'Stop reading' : 'Read aloud'} active={speaking} onclick={() => toggleSpeak(message)}>
              {#if speaking}<VolumeX size={15} />{:else}<Volume2 size={15} />{/if}
            </IconButton>
          {/if}
          {#if rateable}
            <IconButton title={rating?.value === 1 ? 'Remove rating' : 'Good response'} onclick={rateUp}>
              <ThumbsUp size={15} style={rating?.value === 1 ? 'color:var(--ok, #10a37f)' : ''} />
            </IconButton>
            <span class="rateme">
              <IconButton
                title={rating?.value === -1 ? 'Remove rating' : 'Poor response'}
                onclick={rateDown}
              >
                <ThumbsDown size={15} style={rating?.value === -1 ? 'color:var(--danger, #ef4444)' : ''} />
              </IconButton>
              {#if commentOpen}
                <div class="ratepop" role="dialog" aria-label="Tell us what went wrong">
                  <textarea
                    class="ratera"
                    rows="3"
                    maxlength="300"
                    placeholder="What could be better? (optional)"
                    aria-label="Rating comment"
                    bind:value={commentText}
                    bind:this={commentTa}
                    onkeydown={(e) => {
                      if (e.key === 'Escape') {
                        e.stopPropagation();
                        commentOpen = false;
                      } else if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                        e.preventDefault();
                        saveComment();
                      }
                    }}></textarea>
                  <div class="flex items-center justify-end gap-1.5 pt-1.5">
                    <button type="button" class="skipbtn" onclick={() => (commentOpen = false)}>Skip</button>
                    <button type="button" class="savebtn" disabled={!commentText.trim()} onclick={saveComment}>
                      Save
                    </button>
                  </div>
                </div>
              {/if}
            </span>
          {/if}
          {#if forkable}
            <IconButton title="Branch from here" disabled={busy} onclick={() => onfork?.(message)}>
              <GitBranch size={15} />
            </IconButton>
          {/if}
          <time class="timechip" title={fmtDateTime(message.created_at)}>{fmtClock(message.created_at)}</time>
          {#if message.tokens_out}
            <span class="tokcount" title={tokTitle}>
              {message.tokens_in ?? 0}→{message.tokens_out} tok{#if tps} · {tps.toFixed(1)} tok/s{/if}
            </span>
          {/if}
        </div>
      {/if}
    </div>
  </div>
{/if}

<style>
  /* render offscreen rows cheaply without a virtualizer dependency */
  .msg-row {
    content-visibility: auto;
    contain-intrinsic-size: auto 140px;
  }

  /* user: right-aligned neutral bubble (OWUI: rounded-3xl, flat bottom-right
     corner) over the quiet --panel surface token. 92% matches the inline
     edit box so ordinary messages barely ever wrap. */
  .bubble {
    max-width: 92%;
    border-radius: 1.5rem 1.5rem 1.5rem 0.5rem;
    padding: 0.625rem 1rem;
    font-size: 1rem;
    line-height: 1.6;
    background: var(--panel, #2f2f2f);
    white-space: normal;
  }
  .bubble.pending {
    opacity: 0.7;
  }

  /* assistant: model-name label above the text (OWUI response header) */
  .who {
    margin-bottom: 3px;
    font-size: 0.8125rem;
    font-weight: 600;
    line-height: 1.35;
    color: var(--text);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  /* pre-first-token thinking dots — one text line tall, no layout shift (§5) */
  .thinking {
    display: flex;
    align-items: center;
    gap: 5px;
    height: 1.7rem;
  }
  .thinking span {
    width: 5px;
    height: 5px;
    border-radius: 999px;
    background: var(--muted, #a8a8a8);
    animation: dot-pulse 1.2s ease-in-out infinite;
  }
  .thinking span:nth-child(2) {
    animation-delay: 0.15s;
  }
  .thinking span:nth-child(3) {
    animation-delay: 0.3s;
  }
  @keyframes dot-pulse {
    0%,
    60%,
    100% {
      opacity: 0.25;
    }
    30% {
      opacity: 0.9;
    }
  }

  /* reasoning trace: quiet --panel card above the answer (same family as the
     sources pill); live reasoning keeps the header bright while folding away
     to a muted "Thought for Xs" once the answer starts */
  .thinkbox {
    margin-bottom: 0.5rem;
    border-radius: 0.75rem;
    background: var(--panel, #2f2f2f);
  }
  .thinkhead {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    width: 100%;
    border: 0;
    border-radius: 0.75rem;
    background: transparent;
    color: var(--muted, #a8a8a8);
    font-size: 0.75rem;
    padding: 0.4rem 0.7rem;
    cursor: pointer;
    transition:
      color 120ms ease,
      background 120ms ease;
  }
  .thinkhead:hover {
    color: var(--text);
    background: var(--panel-2, #3a3a3a);
  }
  .thinkbox.live .thinkhead {
    color: var(--text);
  }
  .thinkbody {
    max-height: 18rem;
    overflow-y: auto;
    padding: 0 0.75rem 0.6rem;
    font-size: 0.78rem;
    line-height: 1.55;
    color: var(--muted, #a8a8a8);
    white-space: pre-wrap;
    word-break: break-word;
  }

  .timechip {
    font-size: 10px;
    color: var(--muted, #a8a8a8);
    transition: opacity 120ms ease;
  }
  .tokcount {
    margin-left: 4px;
    font-size: 10px;
    color: var(--muted, #a8a8a8);
    font-variant-numeric: tabular-nums;
    transition: opacity 120ms ease;
  }

  /* action bar below assistant text — visible by default so touch (which has
     no hover state) can reach it; hover devices hide until reveal below */
  .acts {
    display: flex;
    align-items: center;
    gap: 2px;
    margin-top: 4px;
    transition: opacity 120ms ease;
  }

  /* ‹ n/m › branch pager (quiet until hovered, OWUI parity) */
  .pager {
    display: inline-flex;
    align-items: center;
    gap: 0;
    margin-right: 4px;
  }
  .pagerlabel {
    min-width: 2.1rem;
    text-align: center;
    font-size: 10px;
    font-variant-numeric: tabular-nums;
    color: var(--muted, #a8a8a8);
    user-select: none;
  }
  .hoverbar {
    display: flex;
    align-items: center;
    gap: 2px;
    transition: opacity 120ms ease;
  }
  /* hover-capable pointers only: fade-until-reveal is a mouse affordance —
     touch keeps everything at opacity 1 (no hover state ever arrives) */
  @media (hover: hover) {
    .acts,
    .hoverbar,
    .timechip,
    .tokcount {
      opacity: 0;
    }
    .group:hover .acts,
    .group:hover .timechip,
    .group:hover .tokcount,
    .acts:focus-within,
    .group:hover .hoverbar,
    .hoverbar:focus-within {
      opacity: 1;
    }
  }
  /* a message the user already rated keeps its bar visible (quiet signal);
     beats the hover-media opacity:0 on specificity, works on both pointers */
  .acts.rated {
    opacity: 1;
  }

  .editbox {
    width: 100%;
    resize: vertical;
    border-radius: 16px;
    border: 1px solid transparent;
    background: var(--panel, #2f2f2f);
    color: var(--text);
    padding: 0.65rem 0.9rem;
    font-size: 1rem;
    line-height: 1.6;
    outline: none;
    font-family: inherit;
    transition: box-shadow 120ms ease;
  }
  .editbox:focus {
    box-shadow: 0 0 0 2px var(--accent-soft, rgb(99 102 241 / 0.18));
  }

  .clamped {
    overflow: hidden;
  }
  /* streaming caret pinned to the content box's bottom-left: absolute so it
     never adds a line of its own (in-flow it wrapped below the last text
     line). Blinks in place at the text start-bottom; no jitter as tokens
     land (the content div is the position:relative anchor). */
  .caret {
    position: absolute;
    left: 0;
    bottom: -2px;
    width: 0.45em;
    height: 1.05em;
    border-radius: 1px;
    background: var(--accent, #6366f1);
    animation: caret-blink 1s steps(2, start) infinite;
  }
  @keyframes caret-blink {
    0%,
    55% {
      opacity: 1;
    }
    56%,
    100% {
      opacity: 0;
    }
  }
  .clampfade {
    position: absolute;
    inset-inline: 0;
    bottom: 0;
    height: 4.5rem;
    pointer-events: none;
    background: linear-gradient(to bottom, transparent, var(--bg, #212121));
  }

  /* quiet red-tinted error line + Retry pill (§5) */
  .errline {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    margin-top: 0.6rem;
    padding: 0.5rem 0.5rem 0.5rem 0.75rem;
    border-radius: 0.75rem;
    background: color-mix(in oklab, var(--danger) 7%, transparent);
  }

  /* web-search-failed chip: same family as .errline, no action (OWUI status
     line parity) — visible without hover so the miss is never silent */
  .searchwarn {
    display: flex;
    align-items: flex-start;
    gap: 0.5rem;
    margin-top: 0.55rem;
    padding: 0.45rem 0.65rem;
    border-radius: 0.75rem;
    background: color-mix(in oklab, var(--danger) 5%, transparent);
    font-size: 0.75rem;
    line-height: 1.5;
    color: var(--muted, #a8a8a8);
  }
  .searchwarn-detail {
    word-break: break-word;
  }
  .retrypill {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    flex: none;
    border: 0;
    background: var(--panel-2, #3a3a3a);
    color: var(--text);
    border-radius: 999px;
    font-size: 0.75rem;
    padding: 0.3rem 0.7rem;
    cursor: pointer;
    transition: background 120ms ease;
  }
  .retrypill:hover:not(:disabled) {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .retrypill:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  /* sources: quiet #2f2f2f pills, no borders (§5) */
  .sourcespill {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    border: 0;
    background: var(--panel, #2f2f2f);
    color: var(--muted, #a8a8a8);
    border-radius: 999px;
    font-size: 0.75rem;
    padding: 0.25rem 0.7rem;
    cursor: pointer;
    transition:
      color 120ms ease,
      background 120ms ease;
  }
  .sourcespill:hover {
    color: var(--text);
    background: var(--panel-2, #3a3a3a);
  }
  .chip {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    max-width: 16rem;
    border: 0;
    border-radius: 0.5rem;
    background: var(--panel, #2f2f2f);
    color: var(--text);
    font-size: 0.75rem;
    padding: 0.25rem 0.6rem;
    text-decoration: none;
    transition: background 120ms ease;
  }
  .chip:hover {
    background: var(--panel-2, #3a3a3a);
  }
  .chipidx {
    color: var(--muted, #a8a8a8);
    font-size: 0.68rem;
    font-variant-numeric: tabular-nums;
  }

  /* 👎 inline comment popover: tiny --panel card above the thumb (wave 2) */
  .rateme {
    position: relative;
    display: inline-flex;
  }
  /* compare model menu: same card family as .ratepop, sits above the bar */
  .cmpme {
    position: relative;
    display: inline-flex;
  }
  .comparepop {
    position: absolute;
    bottom: calc(100% + 6px);
    left: 0;
    z-index: 30;
    width: 15.5rem;
    padding: 0.35rem 0.4rem 0.45rem;
    border-radius: 0.875rem;
    background: var(--panel, #2f2f2f);
    box-shadow: var(--shadow-menu, 0 8px 28px rgb(0 0 0 / 0.45));
    animation: rate-pop 90ms ease-out;
  }
  .cmphead {
    padding: 0.15rem 0.5rem 0.3rem;
    font-size: 0.6875rem;
    color: var(--muted, #a8a8a8);
  }
  .cmpscroll {
    max-height: 14rem;
    overflow-y: auto;
  }
  .cmpprov {
    padding: 0.3rem 0.5rem 0.1rem;
    font-size: 0.625rem;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--faint, #6e6e6e);
  }
  .cmpitem {
    display: flex;
    width: 100%;
    align-items: center;
    gap: 0.4rem;
    border: 0;
    background: transparent;
    color: var(--text);
    border-radius: 0.5rem;
    padding: 0.35rem 0.5rem;
    font-size: 0.78rem;
    cursor: pointer;
    text-align: left;
    transition: background 120ms ease;
  }
  .cmpitem:hover {
    background: var(--panel-2, #3a3a3a);
  }
  .ratepop {
    position: absolute;
    bottom: calc(100% + 6px);
    left: 0;
    z-index: 30;
    width: 15.5rem;
    padding: 0.5rem 0.5rem 0.55rem;
    border-radius: 0.875rem;
    background: var(--panel, #2f2f2f);
    box-shadow: var(--shadow-menu, 0 8px 28px rgb(0 0 0 / 0.45));
    animation: rate-pop 90ms ease-out;
  }
  .ratera {
    width: 100%;
    resize: none;
    border: 0;
    border-radius: 0.625rem;
    background: var(--panel-2, #3a3a3a);
    color: var(--text);
    font-family: inherit;
    font-size: 0.75rem;
    line-height: 1.5;
    padding: 0.4rem 0.5rem;
    outline: none;
  }
  .ratera::placeholder {
    color: var(--faint, #6e6e6e);
  }
  .skipbtn {
    border: 0;
    background: transparent;
    color: var(--muted, #a8a8a8);
    border-radius: 999px;
    font-size: 0.75rem;
    padding: 0.3rem 0.6rem;
    cursor: pointer;
    transition:
      color 120ms ease,
      background 120ms ease;
  }
  .skipbtn:hover {
    color: var(--text);
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .savebtn {
    border: 0;
    background: var(--panel-2, #3a3a3a);
    color: var(--text);
    border-radius: 999px;
    font-size: 0.75rem;
    font-weight: 500;
    padding: 0.3rem 0.7rem;
    cursor: pointer;
    transition: background 120ms ease;
  }
  .savebtn:hover:not(:disabled) {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .savebtn:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
  @keyframes rate-pop {
    from {
      opacity: 0;
      transform: scale(0.97);
    }
    to {
      opacity: 1;
      transform: none;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    .thinking span {
      animation: none;
      opacity: 0.6;
    }
    .caret {
      animation: none;
    }
  }
</style>
