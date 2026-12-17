<script lang="ts">
  // ChatView — FE-chat centerpiece (contract §Frontend). Route /c/{id}.
  // Loads chat+messages, streams via lib/sse.svelte.js with rAF-batched
  // token buffering, owns regenerate/edit-retry semantics, param drawer and
  // the composer. The empty/new-chat ("/") state belongs to Home (FE-shell):
  // with no id this component renders a safe redirect stub and never crashes.
  import type { Chat, Message, SendMessageBody, StreamMeta } from '$lib/api';
  import type {
    StreamTokenData,
    StreamThinkData,
    StreamTitleData,
    StreamSourcesData,
    StreamErrorData,
    StreamUsageData,
  } from '$lib/chatview-api';
  import { copyText } from '$lib/chatview-api';
  import { onShortcut } from '$lib/shortcuts.svelte.js';
  import { withClientContext } from '$lib/clientctx';
  import type { UIMessage } from '$lib/chat/group';
  import * as api from '$lib/api';
  import { navigate } from '$lib/router.svelte.js';
  import { stream, send, regenerate, abort } from '$lib/sse.svelte.js';
  import { session } from '$lib/session.svelte.js';
  import { takePendingPrompt } from '$lib/api-shell';
  import {
    listRatings,
    setRating,
    deleteRating,
    forkChat,
    type RatingsMap,
  } from '$lib/chat-features-api';
  import MessageList from '$lib/chat/MessageList.svelte';
  import Composer from '$lib/chat/Composer.svelte';
  import SuggestChips from '$lib/chat/SuggestChips.svelte';
  import Welcome from '$lib/chat/Welcome.svelte';
  import ParamDrawer from '$lib/chat/ParamDrawer.svelte';
  import Lightbox from '$lib/chat/Lightbox.svelte';
  import IconButton from '$lib/chat/ui/IconButton.svelte';
  import ChatActionsMenu from '$lib/chat/ChatActionsMenu.svelte';
  import { refreshCapabilities, stopSpeaking, models, loadModels } from '$lib/chat/state.svelte.js';

  // fires the staged new-chat prompt exactly once per component instance
  let firedPending = false;
  import { tick } from 'svelte';
  import { uid, isLocalId } from '$lib/chat/group';
  import SlidersHorizontal from 'lucide-svelte/icons/sliders-horizontal';
  import TriangleAlert from 'lucide-svelte/icons/triangle-alert';
  import { push as toast } from '$lib/toast.svelte.js';
  import { chatToPng } from '$lib/chat/sharecard';
  import { brandName } from '$lib/brand.svelte.js';

  let { id = '' }: { id?: string } = $props();

  let chat = $state<Chat | null>(null);
  let messages = $state<UIMessage[]>([]);
  // Branch tree cursor: id of the active branch's newest message. The visible
  // conversation is the parent chain ending here (Open WebUI model); sibling
  // versions stay in `messages` and are reached via the version pager.
  let leafId = $state('');
  let phase = $state<'loading' | 'ready' | 'notfound' | 'error'>('loading');
  let loadError = $state('');
  let drawerOpen = $state(false);

  // Queued sends (Composer Enter/click mid-stream): ChatView owns the list,
  // submit() routes to it while busy, runStream's settle point fires items
  // in order. Cleared whenever the route leaves this chat.
  interface QueuedSend {
    body: SendMessageBody;
    labels: string[];
  }
  let queue = $state<QueuedSend[]>([]);
  // stop pressed, waiting for the stream to actually die (button spinner)
  let stopping = $state(false);
  // Temporary chat (client-side OWUI contract): when enabled, leaving the
  // chat deletes it via DELETE /api/chats/{id} — that's the whole promise.
  let temporary = $state(false);
  // Compare mode (ModelPicker ⇄): while set, EVERY submitted turn is also
  // answered by this model — same user anchor, sibling version, per-turn
  // override (the chat's own model never mutates). Client-only state.
  let compareRef = $state<{ provider_id: string; model_id: string } | null>(null);

  function removeFromQueue(i: number): void {
    queue.splice(i, 1);
  }

  /** Fire the next queued body (submit re-routes if somehow busy again). */
  function drainQueue(): void {
    if (!queue.length) return;
    const next = queue.shift();
    if (next) submit(next.body, next.labels);
  }

  /** Hand a queued row back to the composer for editing (never auto-sends). */
  function editQueued(i: number): void {
    const q = queue[i];
    if (!q) return;
    queue.splice(i, 1);
    window.dispatchEvent(
      new CustomEvent('chatgo:composer-fill', {
        detail: { content: q.body.content, images: q.body.images, labels: q.labels },
      }),
    );
  }

  function reorderQueue(from: number, to: number): void {
    if (from === to || from < 0 || to < 0 || from >= queue.length || to >= queue.length) return;
    const [it] = queue.splice(from, 1);
    queue.splice(to, 0, it);
  }

  const byId = $derived(new Map(messages.map((m) => [m.id, m])));

  /** The active branch root→leaf; falls back to the raw list for chats whose
   *  rows carry no branch metadata (old server build / test fixtures). */
  const visible = $derived.by((): UIMessage[] => {
    if (!messages.length) return messages;
    if (!leafId || !byId.has(leafId)) return messages;
    const chain: UIMessage[] = [];
    const seen = new Set<string>();
    let cur: UIMessage | undefined = byId.get(leafId);
    while (cur && !seen.has(cur.id)) {
      seen.add(cur.id);
      chain.push(cur);
      const p = cur.parent_id || '';
      cur = p ? byId.get(p) : undefined;
    }
    chain.reverse();
    return chain;
  });

  function setLeafFromList(ms: UIMessage[]): void {
    const cur = ms.find((m) => m.is_current);
    leafId = cur?.id ?? (ms.length && ms.some((m) => m.parent_id) ? ms[ms.length - 1].id : '');
  }

  /** Attach a fresh viewKey to every server row (reuse one that's already
   *  present). viewKey is the keyed-each identity: unlike .id it survives the
   *  SSE `meta` local→server rename, so a streaming turn never remounts. */
  function withViewKey(ms: Message[]): UIMessage[] {
    return ms.map((m) => {
      const p = m as UIMessage;
      return { ...p, viewKey: p.viewKey ?? uid() };
    });
  }

  /** Light refetch (no loading phase): tree truth after subtree deletes. */
  async function resync(): Promise<void> {
    try {
      const ms = await api.listMessagesPath(id);
      if (id) {
        messages = withViewKey(ms);
        setLeafFromList(messages);
      }
    } catch {
      /* keep the current view; the next load will catch up */
    }
  }

  // wave-2 features (FE-CHATTER): 👍/👎 map hydrated per chat; affordances
  // hide quietly when their endpoint 404s on this server build
  let ratings = $state<RatingsMap>({});
  let ratingsOk = $state(true);
  let forkOk = $state(true);

  // stream bookkeeping (proxy refs; content mutates notify through the proxy)
  let streamMsg: UIMessage | null = null;
  let tokenBuf = '';
  // reasoning-trace deltas ride their own buffer but share the one rAF flush
  let thinkBuf = '';
  let rafId = 0;
  let aborted = false;
  /** wall-clock start of the current stream, for the tok/s readout (local-only:
   *  the server persists token counts but not the clock; OWUI parity hover) */
  let streamT0 = 0;
  /** reasoning timing (ms): first `think` delta → first answer token; feeds
   *  the collapsible block's "Thought for Xs" label (never persisted) */
  let thinkT0 = 0;
  let answerT0 = 0;

  // Esc-Esc retract request from the Composer (armed for the CURRENT stream
  // only; the stop button never sets it). retractChat pins the chat that
  // armed it — the settle handler may run after a route switch.
  let retractPending = false;
  let retractChat = '';

  // ---------------- load ----------------

  let loadSeq = 0;
  async function load(): Promise<void> {
    if (!id) return;
    const seq = ++loadSeq;
    phase = 'loading';
    loadError = '';
    chat = null;
    messages = [];
    leafId = '';
    ratings = {};
    ratingsOk = true;
    // Ratings hydrate in parallel — never gates the chat from opening.
    void listRatings(id)
      .then((r) => {
        if (seq === loadSeq) ratings = r;
      })
      .catch((err: unknown) => {
        if (seq === loadSeq && (err as api.ApiError)?.status === 404) ratingsOk = false;
      });
    try {
      // view=path: the server walks the active branch, so a chat whose total
      // rows (sibling versions included) exceed a linear page loads whole.
      const [c, ms] = await Promise.all([api.getChat(id), api.listMessagesPath(id)]);
      if (seq !== loadSeq) return;
      chat = c;
      // ⌘K palette ⌁ recents: CommandPalette can't hook ChatView opens, so
      // the open is announced on the bus (its listener merges by detail.id).
      window.dispatchEvent(
        new CustomEvent('chatgo:chat-opened', { detail: { id: c.id, title: c.title || 'Untitled' } }),
      );
      messages = withViewKey(ms);
      setLeafFromList(messages);
      phase = 'ready';
      // First-run handoff: sidebar/new-chat stages a prompt for this chat
      // (takePendingPrompt, see docs/FE-SHELL-UI.md).
      if (!firedPending) {
        firedPending = true;
        const pending = takePendingPrompt(id);
        if (pending) {
          // Home-armed compare (picker ⇄ on the home screen): set this chat's
          // compare mode BEFORE the auto-send so the opening turn gets both
          // answers. The chat itself still belongs to its main model.
          if (pending.compare) compareRef = pending.compare;
          void Promise.resolve().then(() =>
            submit({ content: pending.content, search: pending.search || undefined }),
          );
        }
      }
    } catch (err) {
      if (seq !== loadSeq) return;
      const status = (err as api.ApiError)?.status;
      if (status === 404 || status === 401 || status === 403) {
        phase = 'notfound'; // contract: other users' chats answer 404; don't leak more
      } else {
        phase = 'error';
        loadError = String((err as Error)?.message ?? err);
      }
    }
  }

  $effect(() => {
    if (!id) return;
    // Prime the shared model cache alongside the chat fetch so the picker
    // trigger and assistant wordmark resolve display names on a fresh load
    // (loadModels is idempotent — ModelPicker reuses the same promise).
    void loadModels();
    void load();
  });

  // abort in-flight work when switching chats / unmounting
  $effect(() => {
    void id;
    return () => {
      if (stream.active) abort();
      if (rafId) {
        cancelAnimationFrame(rafId);
        rafId = 0;
      }
      tokenBuf = '';
      thinkBuf = '';
      thinkT0 = 0;
      answerT0 = 0;
      streamMsg = null;
      aborted = false;
      queue = []; // queued sends belong to the chat being left, never the next
      compareRef = null; // compare mode is per-chat too (it names a peer model)
      stopSpeaking();
    };
  });

  // Temporary-chat contract (OWUI): the mode is client-only; when the user
  // leaves with the switch still on, the persisted chat is deleted and the
  // sidebar's path-change refresh drops it. `temporary` is read untracked in
  // the cleanup on purpose — toggling off mid-chat must keep the chat.
  $effect(() => {
    const cid = id;
    return () => {
      if (temporary && cid) void api.deleteChat(cid).catch(() => {});
    };
  });

  // Esc-Esc in the Composer: stop AND retract the cancelled exchange once the
  // stream settles. Deliberately NOT fired from the keypress itself — the
  // server persists the partial as the stream dies, so the delete must wait
  // for the local settle (runStream's finally) and rides the endpoint's 409
  // retry for the server-side persist to finish. The stop button dispatches
  // nothing: stop-and-keep-the-partial stays ChatGPT parity.
  $effect(() => {
    const onRetract = () => {
      retractPending = true;
      retractChat = id;
    };
    window.addEventListener('chatgo:retract-request', onRetract);
    return () => window.removeEventListener('chatgo:retract-request', onRetract);
  });

  // title → document.title (shell mirrors the tab; sidebar listens on the
  // chatgo:title event — see docs/FE-CHAT-UI.md)
  $effect(() => {
    const t = chat?.title?.trim() || (phase === 'ready' ? 'New chat' : 'Chat');
    document.title = `${t} — ChatGo`;
  });
  $effect(() => () => {
    document.title = 'ChatGo';
  });

  // capability probe (search toggle visibility) once auth state is known
  $effect(() => {
    const u = session.user;
    if (session.ready) void refreshCapabilities(u?.role);
  });

  // ---------------- streaming ----------------

  function flushTokens(): void {
    rafId = 0;
    if (!streamMsg) return;
    if (tokenBuf) {
      streamMsg.content += tokenBuf;
      tokenBuf = '';
    }
    if (thinkBuf) {
      streamMsg.thinking = (streamMsg.thinking ?? '') + thinkBuf;
      thinkBuf = '';
    }
  }

  function queueToken(t: string): void {
    if (!t) return;
    tokenBuf += t;
    if (!rafId) rafId = requestAnimationFrame(flushTokens);
  }

  function queueThink(t: string): void {
    if (!t) return;
    if (!thinkT0) thinkT0 = Date.now();
    thinkBuf += t;
    if (!rafId) rafId = requestAnimationFrame(flushTokens);
  }

  function appendPlaceholder(): UIMessage {
    messages.push({
      id: uid(),
      viewKey: uid(),
      chat_id: id,
      role: 'assistant',
      content: '',
      created_at: Math.floor(Date.now() / 1000),
      streaming: true,
    });
    streamMsg = messages[messages.length - 1];
    streamT0 = Date.now();
    thinkT0 = 0;
    answerT0 = 0;
    return streamMsg;
  }

  function makeHandlers(userMsg?: UIMessage) {
    return {
      meta: (data: unknown) => {
        const d = data as Partial<StreamMeta> | null;
        if (streamMsg && d?.message_id) {
          const oldId = streamMsg.id;
          if (d.user_message_id) {
            // reconcile the optimistic user row with its persisted twin so the
            // branch tree (parent_id links + pager siblings) is exact.
            if (userMsg) userMsg.id = d.user_message_id;
            streamMsg.parent_id = d.user_message_id;
          }
          streamMsg.id = d.message_id;
          if (leafId === oldId) leafId = d.message_id;
          if (d.chat_id) streamMsg.chat_id = d.chat_id;
        }
      },
      title: (data: unknown) => {
        const t = (data as StreamTitleData | null)?.title?.trim();
        if (!t) return;
        if (chat) chat.title = t;
        window.dispatchEvent(new CustomEvent('chatgo:title', { detail: { chat_id: id, title: t } }));
        // keep the palette's recents entry title fresh (merged by detail.id)
        window.dispatchEvent(new CustomEvent('chatgo:chat-opened', { detail: { id, title: t } }));
      },
      sources: (data: unknown) => {
        const d = (data as StreamSourcesData | null) ?? {};
        if (!streamMsg) return;
        if (d.items?.length) streamMsg.sources = d.items;
        if (d.error) streamMsg.search_error = d.error;
      },
      think: (data: unknown) => queueThink((data as StreamThinkData | null)?.content ?? ''),
      token: (data: unknown) => {
        const c = (data as StreamTokenData | null)?.content ?? '';
        if (c && !answerT0) answerT0 = Date.now();
        queueToken(c);
      },
      done: (data: unknown) => {
        const u = (data as StreamUsageData | null)?.usage;
        if (u && streamMsg) {
          streamMsg.tokens_in = u.in;
          streamMsg.tokens_out = u.out;
        }
        if (streamMsg && streamT0) {
          streamMsg.duration_ms = Date.now() - streamT0; // powers the tok/s readout
        }
        if (streamMsg && thinkT0 && !streamMsg.thinking_ms) {
          // reasoning ended when the answer began (or at the terminal event
          // if the model never answered) — powers "Thought for Xs"
          streamMsg.thinking_ms = (answerT0 || Date.now()) - thinkT0;
        }
      },
      error: (data: unknown) => {
        if (streamMsg) streamMsg.error = (data as StreamErrorData | null)?.message || 'Generation failed';
      },
    };
  }

  function finishStream(userMsg?: UIMessage): void {
    stopping = false;
    if (rafId) {
      cancelAnimationFrame(rafId);
      rafId = 0;
    }
    flushTokens();
    if (userMsg) userMsg.pending = false;
    if (streamMsg) {
      streamMsg.streaming = false;
      if (aborted) {
        if (!streamMsg.content) {
          const i = messages.indexOf(streamMsg);
          if (i >= 0) messages.splice(i, 1);
        } else {
          streamMsg.stopped = true;
        }
      } else if (stream.error && !streamMsg.error) {
        streamMsg.error = stream.error; // transport failure, not an `error` event
      }
    }
    streamMsg = null;
    tokenBuf = '';
    thinkBuf = '';
    thinkT0 = 0;
    answerT0 = 0;
    aborted = false;
  }

  async function runStream(p: Promise<void>, userMsg?: UIMessage, onSettle?: (ok: boolean) => void): Promise<void> {
    aborted = false;
    try {
      await p;
    } finally {
      // Settle point: the SSE pump is fully done (stream.active false, tokens
      // flushed). If Esc-Esc armed a retract for THIS stream, consume the
      // request here — after finishStream, so the local rows exist in their
      // final shape before the endpoint call deletes them.
      const cid = retractPending ? retractChat : '';
      retractPending = false;
      const target = cid ? streamMsg : null;
      // ok = answer ran to completion (not stopped, no transport/server
      // error): only then may a compare continuation fire. Captured BEFORE
      // finishStream normalizes the stream state.
      const ok = !aborted && !cid && !stream.error && !streamMsg?.error;
      finishStream(userMsg);
      if (cid && target) {
        // Queued sends wait for the retract + resync to settle so the next
        // send parents onto the re-landed leaf, not the deleted exchange.
        void retractExchange(cid, target).then(() => drainQueue());
      } else {
        // Continuation (compare pass) first: it claims the single stream
        // slot, so queued sends re-park in the queue and drain after it.
        onSettle?.(ok);
        drainQueue(); // settle point: fire any messages queued mid-stream
      }
    }
  }

  /**
   * Delete the cancelled exchange (Esc-Esc). `assistant` carries the server id
   * from the SSE `meta` event; without one (abort before meta) there is nothing
   * to key the delete on, so skip silently. The endpoint answers 409 until the
   * server has finished persisting the partial of the just-killed stream —
   * back off a few times rather than silently losing the retract. A 404 also
   * counts as success: on a 0-token stop the server skips the turn entirely
   * (assistant AND the orphaned user row), so there is nothing left to delete
   * — the resync below reconciles either way. On any other failure stay
   * honest: console.warn and keep the rows.
   */
  async function retractExchange(cid: string, assistant: UIMessage): Promise<void> {
    const mid = assistant.id;
    if (isLocalId(mid)) return;
    // Small grace for the server to finish draining the canceled turn: its
    // persist runs detached and lands a beat after our abort, during which the
    // endpoint answers 409 (and Chrome logs any 409 fetch as a console error).
    // The retry loop below stays as the honest guard, not the normal path.
    await new Promise((r) => setTimeout(r, 250));
    for (let attempt = 0; ; attempt++) {
      try {
        await api.retractMessage(cid, mid);
        break;
      } catch (err) {
        const status = (err as api.ApiError)?.status;
        if (status === 409 && attempt < 4) {
          await new Promise((r) => setTimeout(r, 120 * (attempt + 1)));
          continue;
        }
        if (status === 404) break; // empty-stop: server already skipped everything
        console.warn('chatgo: retract failed', err);
        return;
      }
    }
    // The server retracts the whole version slot (every sibling version of the
    // cancelled exchange + their subtrees) and re-lands the leaf beside it —
    // a superset of these two local rows, so refetch the tree instead of a
    // hand splice. Awaited so a queued resend (runStream) parents onto the
    // fresh leaf the resync installs.
    if (cid === id) await resync();
  }

  // Branch tree helpers ----------------------------------------------------
  // sibling pagers: versions sharing (parent_id, role), newest last.
  const versionInfo = $derived.by(() => {
    const groups = new Map<string, string[]>();
    for (const m of messages) {
      if (!m.parent_id) continue;
      const k = `${m.parent_id}|${m.role}`;
      const arr = groups.get(k);
      if (arr) arr.push(m.id);
      else groups.set(k, [m.id]);
    }
    const info = new Map<string, { i: number; n: number; ids: string[] }>();
    for (const ids of groups.values()) {
      ids.forEach((mid, i) => info.set(mid, { i, n: ids.length, ids }));
    }
    return info;
  });

  /** Page to the ‹ prev / next › sibling version of `m` (Open WebUI model):
   *  server lands on that version's deepest continuation and returns the new
   *  leaf, so a mid-conversation switch keeps everything below intact. */
  function pageVersion(m: UIMessage, dir: -1 | 1): void {
    if (!id || stream.active || streamMsg) return;
    const info = versionInfo.get(m.id);
    if (!info || info.n < 2) return;
    const target = info.ids[info.i + dir];
    if (!target || target === m.id) return;
    api
      .switchBranch(id, target)
      .then((r) => {
        if (r?.leaf_id) leafId = r.leaf_id;
      })
      .catch(() => void resync());
  }

  /** Model display name for the assistant wordmark + the Welcome subline. */
  const modelLabel = $derived.by(() => {
    const mid = chat?.model_id;
    if (!mid) return 'ChatGo';
    const e =
      models.items.find((x) => x.provider_id === chat?.provider_id && x.model_id === mid) ??
      models.items.find((x) => x.model_id === mid);
    return e?.display || mid;
  });

  // Suggestions rail: offered once the chain ends in a COMPLETED assistant
  // turn (see SuggestChips; the #key resets it per exchange).
  const lastVisible = $derived(visible.length ? visible[visible.length - 1] : null);
  const canSuggest = $derived(
    !stream.active &&
      !!lastVisible &&
      lastVisible.role === 'assistant' &&
      !(lastVisible as { pending?: boolean }).pending &&
      (lastVisible.content ?? '').trim().length > 0,
  );

  // Chat → PNG share card (pure client-side; see lib/chat/sharecard.ts).
  async function exportImageCard(): Promise<void> {
    try {
      await chatToPng({
        title: chat?.title || 'Untitled chat',
        modelLabel: modelLabel,
        brand: brandName(),
        messages: visible.map((m) => ({ role: m.role, content: m.content })),
      });
    } catch (e) {
      toast(`Could not save the image: ${String((e as Error)?.message ?? e)}`, 'error');
    }
  }

  // ⌘⇧C (OWUI parity): copy the last COMPLETED assistant answer. Reads the
  // derived chain from inside the handler (untracked) so the effect never
  // re-registers; settled rows only — never a half-streamed reply or a local
  // placeholder that failed to persist.
  function copyLastResponse(): void {
    for (let i = visible.length - 1; i >= 0; i--) {
      const m = visible[i];
      if (m.role === 'assistant' && !m.streaming && !isLocalId(m.id) && (m.content ?? '').trim()) {
        void copyText(m.content).then((ok) =>
          toast(ok ? 'Copied' : 'Copy failed', ok ? 'success' : 'error', 2000),
        );
        return;
      }
    }
  }
  // onShortcut returns its unregister fn — returning it makes the effect's
  // teardown do the cleanup. ChatView only mounts in-app, so the combo is
  // safe to own here.
  $effect(() => onShortcut('mod+shift+c', copyLastResponse));

  function submit(body: SendMessageBody, labels: string[] = []): void {
    if (!id || !chat) return;
    withClientContext(body);
    // Mid-stream send: park it in the queue (rendered above the composer) —
    // runStream's settle point fires items in order once this stream ends.
    if (stream.active || streamMsg) {
      queue.push({ body, labels });
      return;
    }
    const now = Math.floor(Date.now() / 1000);
    const parent = leafId || (messages.length ? messages[messages.length - 1].id : '');
    messages.push({
      id: uid(),
      viewKey: uid(),
      chat_id: id,
      role: 'user',
      parent_id: parent,
      content: body.content,
      created_at: now,
      pending: true,
    });
    const userMsg = messages[messages.length - 1];
    const ph = appendPlaceholder();
    ph.parent_id = userMsg.id; // local id; `meta` reconciles to the server id
    leafId = ph.id;
    // Compare mode: once the chat model's answer lands, re-answer THIS user
    // turn with the compare model (sibling version, per-turn override).
    // Skipped when the target is the chat's own model for this turn.
    const cmp =
      compareRef &&
      !(compareRef.provider_id === chat.provider_id && compareRef.model_id === chat.model_id)
        ? { ...compareRef }
        : null;
    const chatAtSend = id;
    void runStream(send(id, body, makeHandlers(userMsg)), userMsg, (ok) => {
      if (ok && cmp && id === chatAtSend) compareFromUser(userMsg.id, cmp);
    });
  }

  /**
   * Regenerate this assistant message. `branch` mode keeps the old answer as a
   * sibling version (paged with ‹ n/m ›); the tail after it is dropped from
   * the visible chain but retained in the tree. Falls back to the legacy
   * truncate-and-redo when the branch insert can't apply (e.g. an un-persisted
   * local message, or an older server without branch support).
   */
  function retry(m: UIMessage): void {
    if (!id || stream.active || streamMsg) return;
    const search = (m.sources?.length ?? 0) > 0 ? true : undefined;
    const canBranch = !isLocalId(m.id) && !!m.parent_id;
    if (!canBranch) {
      const i = messages.indexOf(m);
      if (i < 0) return;
      messages.splice(i);
      const ph = appendPlaceholder();
      ph.parent_id = i > 0 ? messages[i - 1].id : '';
      leafId = ph.id;
      void runStream(regenerate(id, isLocalId(m.id) ? undefined : m.id, withClientContext({ search }), makeHandlers()));
      return;
    }
    const ph = appendPlaceholder();
    ph.parent_id = m.parent_id; // sibling beside the old answer
    leafId = ph.id;
    void runStream(regenerate(id, m.id, withClientContext({ search, branch: true }), makeHandlers()));
  }

  /**
   * Compare (OWUI "compare models" inside the chat): re-answer the user turn
   * anchored at userId with another model. Server-side this is the sameUser
   * sibling flow — no new user row, the answer lands as another child of the
   * anchored user turn (paged with ‹ n/m ›, wordmarked with its producing
   * model), and the chat's own model is never mutated. Single-stream slot
   * must be free (idle or just settled).
   */
  function compareFromUser(userId: string, ref: { provider_id: string; model_id: string }): void {
    if (!id || stream.active || streamMsg || isLocalId(userId)) return;
    const ph = appendPlaceholder();
    ph.parent_id = userId; // sibling under the same user turn
    ph.provider_id = ref.provider_id; // pre-stamp: wordmark shows it while streaming
    ph.model_id = ref.model_id;
    leafId = ph.id;
    void runStream(
      regenerate(
        id,
        userId,
        withClientContext({ branch: true, provider_id: ref.provider_id, model_id: ref.model_id }),
        makeHandlers(),
      ),
    );
  }

  /** Row-level ⇄ entry point: compare from an assistant answer (its parent
   *  user row is the anchor). */
  function compareMsg(m: UIMessage, ref: { provider_id: string; model_id: string }): void {
    if (!isLocalId(m.id) && m.parent_id) compareFromUser(m.parent_id, ref);
  }

  /**
   * Edit a user message → branch. The old user turn and its descendants stay
   * in the tree; a new sibling user turn is persisted (via regenerate from the
   * user anchor with branch) and the assistant regenerates under it. Legacy
   * fallback (no parent / older server): the original optimistic-replace +
   * truncate-and-redo.
   */
  function edit(m: UIMessage, content: string): void {
    if (!id || stream.active || streamMsg) return;
    const canBranch = !isLocalId(m.id) && !!m.parent_id;
    if (!canBranch) {
      const i = messages.indexOf(m);
      if (i < 0) return;
      m.content = content;
      messages.splice(i + 1);
      const ph = appendPlaceholder();
      ph.parent_id = m.id;
      leafId = ph.id;
      void runStream(regenerate(id, isLocalId(m.id) ? undefined : m.id, { content }, makeHandlers(m)), m);
      return;
    }
    const now = Math.floor(Date.now() / 1000);
    messages.push({
      id: uid(),
      viewKey: uid(),
      chat_id: id,
      role: 'user',
      parent_id: m.parent_id,
      content,
      created_at: now,
      pending: true,
    });
    // Read the row back THROUGH the $state array (submit() does the same):
    // handlers must mutate the reactive proxy, not the raw object — writes
    // to the raw object are invisible to the derived chain walk, which used
    // to leave the visible conversation collapsed to the new answer alone
    // after `meta` renamed this row to its persisted id.
    const nu = messages[messages.length - 1];
    const ph = appendPlaceholder();
    ph.parent_id = nu.id; // `meta` renames nu to the server id + reparents ph
    leafId = ph.id;
    void runStream(regenerate(id, m.id, { content, branch: true }, makeHandlers(nu)), nu);
  }

  /** OWUI "Continue Response": a sibling answer that picks up exactly where
   *  this one stopped. Branch-regenerate from the assistant anchor — the
   *  server replays the partial text in-prompt and persists the replacement
   *  beside the original. Older rows without branch metadata fall back to a
   *  plain retry. */
  function continueMsg(m: UIMessage): void {
    if (!id || stream.active || streamMsg) return;
    if (isLocalId(m.id) || !m.parent_id) {
      retry(m);
      return;
    }
    const ph = appendPlaceholder();
    ph.parent_id = m.parent_id; // sibling beside the truncated answer
    leafId = ph.id;
    void runStream(
      regenerate(id, m.id, {
        branch: true,
        content:
          'Continue your previous response from exactly where it stopped. Do not repeat anything already written.',
      }, makeHandlers()),
    );
  }

  function stop(): void {
    stopping = true;
    aborted = true;
    abort();
  }

  function chatUpdated(c: Chat): void {
    chat = c;
  }

  // Inline header rename (OWUI/ChatGPT parity): click the title, type,
  // Enter/blur commits, Esc reverts. Same patchChat call the sidebar uses.
  let titleEditing = $state(false);
  let titleDraft = $state('');
  let titleSaving = $state(false);
  let titleInput = $state<HTMLInputElement | null>(null);
  $effect(() => {
    if (!titleEditing) return;
    void tick().then(() => {
      titleInput?.focus();
      titleInput?.select();
    });
  });
  function startTitleEdit(): void {
    titleDraft = chat?.title ?? '';
    titleEditing = true;
  }
  function cancelTitleEdit(): void {
    titleDraft = chat?.title ?? ''; // blur follows Esc → commit sees no change
    titleEditing = false;
  }
  function commitTitleEdit(): void {
    titleEditing = false;
    const t = titleDraft.trim();
    if (!id || !chat || titleSaving || !t || t === (chat.title ?? '')) return;
    titleSaving = true;
    api
      .patchChat(id, { title: t })
      .then((c) => {
        chat = c;
        window.dispatchEvent(new CustomEvent('chatgo:title', { detail: { chat_id: id, title: c.title } }));
      })
      .catch((err: unknown) => toast(`Rename failed: ${String((err as Error)?.message ?? err)}`, 'error'))
      .finally(() => (titleSaving = false));
  }

  // ---------------- ratings (FE-CHATTER wave 2) ----------------

  /** Optimistic 👍/👎 flip; same icon again clears. Rolls back on failure. */
  function rate(m: UIMessage, value: 1 | -1): void {
    if (!id || isLocalId(m.id)) return;
    const prev = ratings[m.id];
    const restore = (): void => {
      if (prev) ratings[m.id] = prev;
      else delete ratings[m.id];
    };
    if (prev?.value === value) {
      delete ratings[m.id];
      deleteRating(id, m.id).catch((err: unknown) => {
        restore();
        if ((err as api.ApiError)?.status === 404) ratingsOk = false;
      });
    } else {
      ratings[m.id] = { value };
      setRating(id, m.id, value).catch((err: unknown) => {
        restore();
        if ((err as api.ApiError)?.status === 404) ratingsOk = false;
      });
    }
  }

  /** Attach (or replace) the optional 👎 comment on the current rating. */
  function saveRatingComment(m: UIMessage, comment: string): void {
    if (!id || isLocalId(m.id)) return;
    const prev = ratings[m.id];
    const value = prev?.value ?? -1;
    ratings[m.id] = { value, comment };
    setRating(id, m.id, value, comment).catch((err: unknown) => {
      if (prev) ratings[m.id] = prev;
      else delete ratings[m.id];
      if ((err as api.ApiError)?.status === 404) ratingsOk = false;
    });
  }

  // ---------------- fork ----------------

  /** POST /fork copies messages ≤ this one into a new chat, then switches. */
  function forkFrom(m: UIMessage): void {
    if (!id || isLocalId(m.id) || stream.active || streamMsg) return;
    forkChat(id, m.id)
      .then((c) => {
        toast('Forked', 'success', 2000);
        // sidebar refreshes itself on location.path changes
        navigate(`/c/${c.id}`);
      })
      .catch((err: unknown) => {
        if ((err as api.ApiError)?.status === 404) {
          forkOk = false; // endpoint absent — hide the affordance quietly
          return;
        }
        toast(`Fork failed: ${String((err as Error)?.message ?? err)}`, 'error');
      });
  }
</script>

{#if id}
  {#key id}
    <div class="flex h-full min-h-0">
      <section class="flex min-w-0 flex-1 flex-col">
        <header
          class="flex h-11 flex-none items-center gap-2 border-b px-4"
          style="border-color:var(--border); background:var(--bg)"
        >
          {#if phase === 'ready'}
            {#if titleEditing}
              <input
                class="titleinput min-w-0 flex-1"
                bind:this={titleInput}
                bind:value={titleDraft}
                maxlength="200"
                aria-label="Chat title"
                onkeydown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    commitTitleEdit();
                  } else if (e.key === 'Escape') {
                    e.stopPropagation();
                    cancelTitleEdit();
                  }
                }}
                onblur={commitTitleEdit}
              />
            {:else}
              <button
                type="button"
                class="titlebtn min-w-0 flex-1 truncate text-left"
                title="Click to rename"
                onclick={startTitleEdit}>{chat?.title || 'New chat'}</button
              >
            {/if}
            <IconButton title="Chat parameters" active={drawerOpen} onclick={() => (drawerOpen = !drawerOpen)}>
              <SlidersHorizontal size={15} />
            </IconButton>
            <ChatActionsMenu {chat} onupdated={chatUpdated} onexportimage={exportImageCard} />
          {:else}
            <div class="flex-1"></div>
          {/if}
        </header>

        {#if phase === 'loading'}
          <div class="mx-auto w-full max-w-[48rem] flex-1 px-4 pt-8" aria-busy="true" aria-label="Loading chat">
            {#each [96, 168, 120, 144] as h (h)}
              <div class="mb-7 animate-pulse rounded-xl" style="height:{h * 0.55}px; background:var(--panel)"></div>
            {/each}
          </div>
        {:else if phase === 'notfound'}
          <div class="flex flex-1 flex-col items-center justify-center gap-2 px-6 text-center">
            <TriangleAlert size={26} style="color:var(--muted)" />
            <p class="text-sm font-medium">Chat not found</p>
            <p class="text-xs" style="color:var(--muted)">It may have been deleted.</p>
            <a
              class="mt-2 text-sm"
              style="color:var(--acc)"
              href="/"
              onclick={(e) => {
                e.preventDefault();
                navigate('/');
              }}>Start a new chat</a
            >
          </div>
        {:else if phase === 'error'}
          <div class="flex flex-1 flex-col items-center justify-center gap-2 px-6 text-center">
            <TriangleAlert size={26} style="color:var(--danger)" />
            <p class="text-sm font-medium">Couldn’t load this chat</p>
            <p class="max-w-sm text-xs" style="color:var(--muted)">{loadError}</p>
            <button
              class="mt-2 rounded-full px-3.5 py-1.5 text-sm"
              style="background:var(--panel); color:var(--text)"
              onclick={() => void load()}>Try again</button
            >
          </div>
        {:else}
          {#if visible.length}
            <MessageList
              messages={visible}
              {versionInfo}
              onversion={pageVersion}
              wordmark={modelLabel}
              {ratings}
              busy={stream.active}
              onretry={retry}
              oncontinue={continueMsg}
              oncompare={compareMsg}
              onedit={edit}
              onrate={ratingsOk ? rate : undefined}
              onratecomment={ratingsOk ? saveRatingComment : undefined}
              onfork={forkOk ? forkFrom : undefined}
            />
          {:else}
            <!-- empty chat: OWUI-style welcome + suggestion grid (sends on click) -->
            <Welcome model={modelLabel} onselect={(p) => submit({ content: p })} />
          {/if}
          {#if canSuggest}
            {#key lastVisible?.id}
              <SuggestChips chatId={id} onselect={(t) => submit({ content: t })} />
            {/key}
          {/if}
          <Composer
            chat={chat}
            busy={stream.active}
            {stopping}
            {queue}
            {temporary}
            onsend={submit}
            onstop={stop}
            onupdated={chatUpdated}
            onremovequeued={removeFromQueue}
            oneditqueued={editQueued}
            onreorderqueue={reorderQueue}
            ontemporary={(v) => (temporary = v)}
            compare={compareRef}
            oncompare={(r) => (compareRef = r)}
          />
        {/if}
      </section>

      <ParamDrawer
        chatId={id}
        params={chat?.params}
        open={drawerOpen}
        onclose={() => (drawerOpen = false)}
        onupdated={chatUpdated}
      />
      <Lightbox />
    </div>
  {/key}
{:else}
  <!-- New-chat "/" is Home's job (FE-shell). Route param is always present for
       /c/:id, so this is only a defensive fallback — never crash, never crash. -->
  <div class="flex h-full items-center justify-center" style="color:var(--muted)">
    <a href="/" style="color:var(--acc)">Start a new chat</a>
  </div>
{/if}

<style>
  .titlebtn {
    border: 0;
    background: transparent;
    color: var(--text);
    font-size: 0.875rem;
    font-weight: 500;
    cursor: text;
    border-radius: 0.375rem;
    padding: 2px 6px;
    margin-left: -6px;
    transition: background 120ms ease;
  }
  .titlebtn:hover {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .titleinput {
    background: var(--panel, #2f2f2f);
    color: var(--text);
    border: 1px solid var(--border, rgb(255 255 255 / 0.1));
    border-radius: 0.5rem;
    padding: 2px 8px;
    font-size: 0.875rem;
    font-weight: 500;
  }
</style>
