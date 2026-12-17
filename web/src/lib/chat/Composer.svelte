<script lang="ts">
  // Composer (docs/DESIGN-POLISH.md §6 — "THE ChatGPT moment", OWUI pass):
  // rounded-3xl container, transparent autosize textarea, footer row with
  // [attach] [model picker] [search] [knowledge] … [temporary] [mic] [stop]
  // [send]. The send circle is always the up-arrow primary button: while a
  // response streams, sending again ENQUEUES (ChatView owns the queue and
  // auto-fires items when the stream settles); a separate stop circle shows
  // mid-stream. Temporary-chat switch dashed-frames the pill (OWUI contract:
  // ChatView deletes the chat on leave). Enter/⌘Enter semantics keep the
  // chatgo-send-enter pref; image attach via paste/drag/clip → /api/files;
  // Web Speech mic; stop wired to the existing abort path.
  import type { Chat, SendMessageBody } from '$lib/api';
  import * as api from '$lib/api';
  import ModelPicker from './ModelPicker.svelte';
  import SlashPrompts from './SlashPrompts.svelte';
  import ShortcutsHelp from './ShortcutsHelp.svelte';
  import IconButton from './ui/IconButton.svelte';
  import { capabilities } from './state.svelte.js';
  import { prefersEnterSend, formatBytes, lsGet, lsSet, LS_KEYS } from '$lib/chatview-api';
  import {
    listKbCached,
    kbIdsFromChat,
    withKbIds,
    listPromptsCached,
    filterPrompts,
    type KbCollection,
    type PromptEntry,
  } from '$lib/chat-features-api';
  import { navigate } from '$lib/router.svelte.js';
  import { onShortcut } from '$lib/shortcuts.svelte.js';
  import { push as toast } from '$lib/toast.svelte.js';
  import Plus from 'lucide-svelte/icons/plus';
  import Mic from 'lucide-svelte/icons/mic';
  import MicOff from 'lucide-svelte/icons/mic-off';
  import PhoneCall from 'lucide-svelte/icons/phone-call';
  import BookOpen from 'lucide-svelte/icons/book-open';
  import SearchToggle from './SearchToggle.svelte';
  import Check from 'lucide-svelte/icons/check';
  import ArrowUp from 'lucide-svelte/icons/arrow-up';
  import Square from 'lucide-svelte/icons/square';
  import FileText from 'lucide-svelte/icons/file-text';
  import X from 'lucide-svelte/icons/x';
  import LoaderCircle from 'lucide-svelte/icons/loader-circle';
  import RotateCw from 'lucide-svelte/icons/rotate-cw';
  import ImageIcon from 'lucide-svelte/icons/image';
  import Paperclip from 'lucide-svelte/icons/paperclip';

  const MAX_IMAGES = 4;
  const MAX_BYTES = 20 * 1024 * 1024;
  const MAX_LINES = 10;
  // Inline text-file attachments (OWUI parity, zero server cost: bytes are
  // read client-side and ride inside the message as a fenced block).
  const MAX_TEXT_FILES = 4;
  const MAX_TEXT_BYTES = 100 * 1024;
  const TEXT_EXT = new Set([
    'txt', 'md', 'markdown', 'csv', 'tsv', 'json', 'jsonl', 'yaml', 'yml', 'toml', 'ini',
    'log', 'xml', 'html', 'htm', 'css', 'scss', 'js', 'mjs', 'jsx', 'ts', 'tsx', 'vue',
    'svelte', 'py', 'go', 'rs', 'rb', 'php', 'java', 'kt', 'c', 'h', 'cpp', 'hpp', 'cs',
    'swift', 'sh', 'bash', 'zsh', 'fish', 'sql', 'graphql', 'env', 'conf', 'lua',
  ]);
  const TEXT_ACCEPT =
    '.txt,.md,.markdown,.csv,.tsv,.json,.jsonl,.yaml,.yml,.toml,.ini,.log,.xml,.html,.htm,.css,.scss,.js,.mjs,.jsx,.ts,.tsx,.vue,.svelte,.py,.go,.rs,.rb,.php,.java,.kt,.c,.h,.cpp,.hpp,.cs,.swift,.sh,.bash,.zsh,.fish,.sql,.graphql,.env,.conf,.lua';

  function extOf(name: string): string {
    const i = name.lastIndexOf('.');
    return i > 0 ? name.slice(i + 1).toLowerCase() : '';
  }
  function isTextFile(f: File): boolean {
    if (f.type.startsWith('image/')) return false;
    return f.type.startsWith('text/') || f.type === 'application/json' || TEXT_EXT.has(extOf(f.name));
  }

  interface Attachment {
    id: string;
    name: string;
    size: number;
    previewUrl: string;
    status: 'uploading' | 'done' | 'error';
    fileId?: string;
    error?: string;
    /** inline text-file content (read client-side); present only on text chips */
    text?: string;
    /** original File kept for retry; null on queue-restored chips (bytes already server-side) */
    file: File | null;
    /** upload percent 0-100 while status === 'uploading' */
    progress?: number;
  }

  let {
    chat,
    busy = false,
    stopping = false,
    queue = [],
    temporary = false,
    onsend,
    onstop,
    onupdated,
    onremovequeued,
    oneditqueued,
    onreorderqueue,
    ontemporary,
    compare = null,
    oncompare,
  }: {
    chat: Chat | null | undefined;
    busy?: boolean;
    /** stop pressed, waiting for the stream to actually die */
    stopping?: boolean;
    /** bodies waiting to fire after the current stream settles (ChatView) */
    queue?: { body: SendMessageBody; labels: string[] }[];
    /** temporary-chat mode: dashed pill + badge; ChatView deletes on leave */
    temporary?: boolean;
    onsend: (body: SendMessageBody, labels: string[]) => void;
    onstop: () => void;
    onupdated?: (c: Chat) => void;
    onremovequeued?: (index: number) => void;
    oneditqueued?: (index: number) => void;
    onreorderqueue?: (from: number, to: number) => void;
    ontemporary?: (v: boolean) => void;
    /** compare-with model (ModelPicker ⇄); ChatView owns the state */
    compare?: { provider_id: string; model_id: string } | null;
    oncompare?: (ref: { provider_id: string; model_id: string } | null) => void;
  } = $props();

  let value = $state('');
  let attachments = $state<Attachment[]>([]);
  let dragging = $state(false);
  // queue drag-reorder bookkeeping
  let dragIdx = $state(-1);
  let dropIdx = $state(-1);
  // whole-window file drag overlay
  let dropHint = $state(false);
  let dragDepth = 0;
  // instance death flag: in-flight uploads must not mutate/toast after the
  // component is gone (api.uploadFile hides its XHR; we can't abort, so the
  // results are silently dropped instead)
  let dead = false;
  // Web-search pill is sticky: once you turn it on it stays on for the next
  // message, chat switch and page reload until you turn it off again.
  let searchOn = $state(lsGet(LS_KEYS.composerSearch) === '1');
  $effect(() => {
    lsSet(LS_KEYS.composerSearch, searchOn ? '1' : '0');
  });
  let sendEnter = $state(prefersEnterSend());
  let ta = $state<HTMLTextAreaElement | null>(null);
  let fileInput = $state<HTMLInputElement | null>(null);
  let shortcutsOpen = $state(false);

  const uploading = $derived(attachments.some((a) => a.status === 'uploading'));
  const canSend = $derived(!!value.trim() && !uploading);

  // ---------- auto-grow ----------
  $effect(() => {
    void value;
    const el = ta;
    if (!el) return;
    el.style.height = 'auto';
    const lineH = parseFloat(getComputedStyle(el).lineHeight) || 21;
    el.style.height = `${Math.min(el.scrollHeight, lineH * MAX_LINES + 2)}px`;
  });

  // ---------- global shortcuts (⌘Enter send, / focus) ----------
  $effect(() => {
    const offSend = onShortcut('mod+enter', () => doSend());
    const offFocus = onShortcut('slash', () => ta?.focus());
    // '?' with and without the shift flag — layouts differ on which one lands
    const offHelp = onShortcut('shift+?', () => (shortcutsOpen = !shortcutsOpen));
    const offHelp2 = onShortcut('?', () => (shortcutsOpen = !shortcutsOpen));
    const offReqFocus = () => ta?.focus();
    const onFill = (ev: Event) => {
      const d = (ev as CustomEvent).detail as
        | { content?: string; images?: { file_id: string }[]; labels?: string[] }
        | undefined;
      if (d) fillComposer(d);
    };
    window.addEventListener('chatgo:focus-composer', offReqFocus);
    window.addEventListener('chatgo:composer-fill', onFill);
    return () => {
      offSend();
      offFocus();
      offHelp();
      offHelp2();
      window.removeEventListener('chatgo:focus-composer', offReqFocus);
      window.removeEventListener('chatgo:composer-fill', onFill);
    };
  });

  // ---------- per-chat draft persistence (OWUI chat-input-{chatId} parity) --
  // sessionStorage survives reloads inside the tab. ChatView remounts the
  // Composer per route ({#key id}), so mount-hydration alone covers chat
  // switches. Home ('/') runs its own pill — the '__new' fallback key only
  // matters if this component ever mounts chatless; that draft is then shared
  // across every such instance (acceptable).
  const DRAFT_MAX = 5000;
  // svelte-ignore state_referenced_locally — the initial capture is the point:
  // ChatView's {#key id} remounts the Composer per chat, so one key per mount
  const draftKey = `chatgo:draft:${chat?.id ?? '__new'}`;
  let draftBase = '';
  let draftHydrated = false;
  let draftTimer: ReturnType<typeof setTimeout> | undefined;

  $effect(() => {
    // one-shot: a draft must never clobber input typed before hydration lands
    if (draftHydrated) return;
    draftHydrated = true;
    try {
      const stored = sessionStorage.getItem(draftKey);
      if (stored) {
        draftBase = stored;
        if (!value) value = stored; // hydrate ONLY into an empty textarea
      }
    } catch {
      /* private mode / storage disabled — drafts are best-effort */
    }
  });

  // debounced save; over-long drafts are skipped (typing is never blocked)
  $effect(() => {
    if (!draftHydrated) return;
    const v = value;
    if (draftTimer !== undefined) clearTimeout(draftTimer);
    draftTimer = setTimeout(() => {
      draftTimer = undefined;
      try {
        if (v && v !== draftBase && v.length <= DRAFT_MAX) sessionStorage.setItem(draftKey, v);
        else if (!v) sessionStorage.removeItem(draftKey);
      } catch {
        /* quota / private mode */
      }
    }, 500);
    return () => {
      if (draftTimer !== undefined) clearTimeout(draftTimer);
    };
  });

  // ---------- auto-focus on chat open ----------
  // ChatView re-mounts the Composer per route ({#key id}), so this fires once
  // as each chat opens. Desktop only: (min-width:768px) and not (pointer:
  // coarse) — phones/tablets must never get the soft keyboard hijacked. Also
  // skipped when focus already sits in another field (e.g. sidebar search).
  let autoFocusDone = false;
  $effect(() => {
    void ta; // re-run once the textarea binding lands
    if (autoFocusDone || !ta) return;
    autoFocusDone = true;
    if (!window.matchMedia('(min-width: 768px)').matches) return;
    if (window.matchMedia('(pointer: coarse)').matches) return;
    const ae = document.activeElement;
    if (
      ae instanceof HTMLInputElement ||
      ae instanceof HTMLTextAreaElement ||
      ae instanceof HTMLSelectElement ||
      (ae instanceof HTMLElement && ae.isContentEditable)
    ) {
      return;
    }
    ta.focus();
  });

  // ---------- Esc two-step while streaming (arm → stop + recall prompt) ----------
  // Esc in the composer during a stream is deliberately NOT a one-key stop:
  // 1st Esc arms (never stops) — shows an accent chip on the hint strip for
  // ESC_ARM_MS and hands the LAST USER MESSAGE back into the textarea (caret
  // at end, focused) so the prompt is ready to tweak and re-send later.
  // 2nd Esc inside the arm window fires the real stop (existing onstop path)
  // AND marks the stream for retract (chatgo:retract-request → ChatView
  // deletes the cancelled exchange once the stream settles).
  // Honest tradeoff: if a draft is already in the textarea we still arm/show
  // the hint but NEVER clobber unsaved input — recall only into an empty box.
  // Own guards win first: the slash popover consumes Esc in handleSlashKey
  // above; the kb/model popovers and the shortcuts modal cancel Esc in their
  // capture-phase listeners, and the inline row editor is a different
  // textarea — none of them can reach this gesture. Not streaming → no-op,
  // even if a previous arm is lingering (arm always dies with the stream).
  const ESC_ARM_MS = 2500;
  let escHint = $state(false);
  let escArmedAt = 0;
  let escTimer: ReturnType<typeof setTimeout> | undefined;

  function clearEscArm(): void {
    if (escTimer !== undefined) clearTimeout(escTimer);
    escTimer = undefined;
    escHint = false;
    escArmedAt = 0;
  }

  // hint dismissals covered by this one effect: stream end, stop, error —
  // busy dropping to false is common to all of them (send clears in doSend)
  $effect(() => {
    if (!busy) clearEscArm();
  });

  function onComposerEsc(): void {
    if (!busy) return; // not streaming → plain no-op
    if (escHint && Date.now() - escArmedAt <= ESC_ARM_MS) {
      clearEscArm();
      // Esc-Esc means RETRACT, a stop-button press does not (button = stop &
      // keep the partial, ChatGPT parity). ChatView listens, waits for the
      // stream to settle, then deletes the cancelled exchange server-side —
      // the recalled prompt stays in the textarea for the edit+resend.
      window.dispatchEvent(new CustomEvent('chatgo:retract-request'));
      onstop(); // second consecutive Esc → the real stop
      return;
    }
    escHint = true;
    escArmedAt = Date.now();
    if (escTimer !== undefined) clearTimeout(escTimer);
    escTimer = setTimeout(clearEscArm, ESC_ARM_MS);
    if (!value.trim()) {
      // MessageList answers synchronously (same bus pattern as
      // chatgo:edit-message); ChatView owns the messages array outside these
      // walls and state.svelte.js exposes no messages store to consume.
      const req = new CustomEvent('chatgo:last-user-request', {
        detail: { content: '', found: false },
      });
      window.dispatchEvent(req);
      const d = req.detail as { content: string; found: boolean };
      if (d.found) {
        value = d.content; // auto-grow $effect re-fits the height
        ta?.focus();
        ta?.setSelectionRange(value.length, value.length); // caret at end
      }
    }
  }

  function onKeydown(e: KeyboardEvent): void {
    if (slashOpen && handleSlashKey(e)) return;
    if (e.key === 'Escape') {
      onComposerEsc();
      return;
    }
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      // ChatGPT-parity: with an EMPTY composer, ↑/↓ hand off to MessageList's
      // inline-edit walk (opens the last user message / moves the open editor).
      // An empty composer makes ↑ unambiguous — inside text it stays caret
      // movement. Guarded: IME composition, slash/kb popovers (the model
      // picker keeps focus out of this textarea, so it can't reach here),
      // modifiers, and mid-stream.
      if (
        !value.trim() &&
        !e.isComposing &&
        !kbOpen &&
        !busy &&
        !e.shiftKey &&
        !e.metaKey &&
        !e.ctrlKey &&
        !e.altKey
      ) {
        e.preventDefault();
        window.dispatchEvent(
          new CustomEvent('chatgo:edit-message', {
            detail: { direction: e.key === 'ArrowUp' ? -1 : 1 },
          }),
        );
      }
      return;
    }
    if (e.key !== 'Enter') return;
    if (e.metaKey || e.ctrlKey) {
      e.preventDefault();
      doSend();
      return;
    }
    if (e.shiftKey) return; // explicit newline
    if (sendEnter && !e.altKey) {
      e.preventDefault();
      doSend();
    }
  }

  function onKeyup(e: KeyboardEvent): void {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Escape') return;
    refreshSlash();
  }

  function doSend(): void {
    const text = value.trim();
    // While a response streams this is a QUEUED send — ChatView.submit routes
    // it to the visible queue instead of starting a second stream.
    if (!text) return;
    if (uploading) {
      toast('Images are still uploading…', 'info');
      return;
    }
    const doneImgs = attachments.filter((a) => a.status === 'done' && a.fileId);
    const images = doneImgs.map((a) => ({ file_id: a.fileId as string }));
    // Inline text files ride inside the message body as fenced blocks, so
    // they survive reload/branching and are searchable — no server storage.
    let content = text;
    for (const a of attachments) {
      if (a.status !== 'done' || a.text === undefined) continue;
      const fence = a.text.includes('```') ? '````' : '```';
      content += `\n\nAttached file ${a.name}:\n${fence}\n${a.text}\n${fence}`;
    }
    onsend(
      {
        content,
        images: images.length ? images : undefined,
        search: capabilities.search && searchOn ? true : undefined,
      },
      doneImgs.map((a) => a.name),
    );
    value = '';
    slashOpen = false;
    slashDismissed = null;
    clearEscArm(); // any send dismisses the Esc arm/hint
    attachments.forEach((a) => URL.revokeObjectURL(a.previewUrl));
    attachments = [];
    // the sent draft is no longer a draft (immediate, not after the debounce)
    draftBase = '';
    try {
      sessionStorage.removeItem(draftKey);
    } catch {
      /* best-effort */
    }
  }

  // ---------- attachments (images upload; text files read inline) ----------
  function addFiles(list: FileList | File[]): void {
    for (const f of Array.from(list)) {
      if (f.type.startsWith('image/')) {
        addImage(f);
        continue;
      }
      if (isTextFile(f)) {
        void addTextFile(f);
      }
      // anything else (pdf, office, audio…): silently ignored, matching the
      // previous behavior for non-images — server-side ingest lives in KB.
    }
  }

  /** (Re)start the upload for one chip; `att` MUST be the array proxy so the
   *  mutations propagate. Late results on a destroyed instance are dropped
   *  silently (no orphan toasts, no writes into a torn-down proxy). */
  function uploadAtt(att: Attachment): void {
    if (!att.file) return;
    att.status = 'uploading';
    att.progress = 0;
    api
      .uploadFile(att.file, chat?.id, (p) => {
        if (dead) return;
        att.progress = p;
      })
      .then((meta) => {
        if (dead) return;
        att.status = 'done';
        att.fileId = meta.id;
      })
      .catch((err: unknown) => {
        if (dead) return;
        att.status = 'error';
        att.error = String((err as Error)?.message ?? 'upload failed');
        toast(`Upload failed: ${att.error}`, 'error');
      });
  }

  function addImage(f: File): void {
    if (attachments.length >= MAX_IMAGES) {
      toast(`Max ${MAX_IMAGES} images per message`, 'error');
      return;
    }
    if (f.size > MAX_BYTES) {
      toast(`${f.name} is ${formatBytes(f.size)} (20 MB limit)`, 'error');
      return;
    }
    const att: Attachment = {
      id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      name: f.name || 'pasted.png',
      size: f.size,
      previewUrl: URL.createObjectURL(f),
      status: 'uploading',
      progress: 0,
      file: f,
    };
    attachments.push(att);
    uploadAtt(attachments[attachments.length - 1]);
  }

  async function addTextFile(f: File): Promise<void> {
    if (attachments.filter((a) => a.text !== undefined).length >= MAX_TEXT_FILES) {
      toast(`Max ${MAX_TEXT_FILES} files per message`, 'error');
      return;
    }
    if (f.size > MAX_TEXT_BYTES) {
      toast(`${f.name} is ${formatBytes(f.size)} (100 KB text limit — use Knowledge for big docs)`, 'error');
      return;
    }
    try {
      const text = await f.text();
      attachments.push({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        name: f.name || 'file.txt',
        size: f.size,
        previewUrl: '', // text chips render an icon, not a thumbnail
        status: 'done',
        text,
        file: null,
      });
    } catch {
      toast(`Could not read ${f.name}`, 'error');
    }
  }

  function removeAttachment(a: Attachment): void {
    URL.revokeObjectURL(a.previewUrl);
    const i = attachments.indexOf(a);
    if (i >= 0) attachments.splice(i, 1);
  }

  function onPaste(e: ClipboardEvent): void {
    const files = e.clipboardData?.files;
    if (files && files.length && Array.from(files).some((f) => f.type.startsWith('image/') || isTextFile(f))) {
      e.preventDefault();
      addFiles(files);
    }
  }

  function onDrop(e: DragEvent): void {
    dragging = false;
    if (e.dataTransfer?.files?.length) {
      e.preventDefault();
      addFiles(e.dataTransfer.files);
    }
  }

  /** Queue row → editor: refill the textarea and restore the image chips.
   *  Restored chips carry no File — the bytes already live server-side, so
   *  only fileId + label round-trip (never auto-sends). A non-empty composer
   *  is NEVER clobbered: the queued row keeps waiting. */
  function fillComposer(d: {
    content?: string;
    images?: { file_id: string }[];
    labels?: string[];
  }): void {
    if (value.trim() || attachments.length) {
      toast('Composer has unsent text — clear it to restore the queued message', 'error', 3000);
      return;
    }
    value = d.content ?? '';
    const room = Math.max(0, MAX_IMAGES - attachments.length); // defensive cap
    (d.images ?? []).slice(0, room).forEach((img, k) => {
      attachments.push({
        id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        name: d.labels?.[k] || 'image',
        size: 0,
        previewUrl: '',
        status: 'done',
        fileId: img.file_id,
        file: null,
      });
    });
    requestAnimationFrame(() => {
      ta?.focus();
      ta?.setSelectionRange(value.length, value.length); // caret at end
    });
  }

  // whole-window file drag: depth counter so nested dragenter/dragleave pairs
  // don't flicker the overlay; armed only when the payload carries Files.
  $effect(() => {
    const filesDrag = (e: DragEvent) => Array.from(e.dataTransfer?.types ?? []).includes('Files');
    const onEnter = (e: DragEvent) => {
      if (!filesDrag(e)) return;
      dragDepth++;
      dropHint = true;
    };
    const onOver = (e: DragEvent) => {
      if (filesDrag(e)) e.preventDefault();
    };
    const onLeave = (e: DragEvent) => {
      if (!filesDrag(e)) return;
      dragDepth = Math.max(0, dragDepth - 1);
      if (!dragDepth) dropHint = false;
    };
    const onWinDrop = (e: DragEvent) => {
      if (!filesDrag(e)) return;
      e.preventDefault(); // veil normally handles the drop; stop stray file-navigation
      dragDepth = 0;
      dropHint = false;
    };
    // an aborted drag (Esc / dropped outside) fires neither drop nor a
    // matching dragleave on every platform — without this the veil sticks
    const onDragEnd = () => {
      dragDepth = 0;
      dropHint = false;
    };
    window.addEventListener('dragenter', onEnter);
    window.addEventListener('dragover', onOver);
    window.addEventListener('dragleave', onLeave);
    window.addEventListener('drop', onWinDrop);
    window.addEventListener('dragend', onDragEnd);
    return () => {
      window.removeEventListener('dragenter', onEnter);
      window.removeEventListener('dragover', onOver);
      window.removeEventListener('dragleave', onLeave);
      window.removeEventListener('drop', onWinDrop);
      window.removeEventListener('dragend', onDragEnd);
      dragDepth = 0;
      dropHint = false;
    };
  });

  function onVeilDrop(e: DragEvent): void {
    e.preventDefault();
    e.stopPropagation();
    dragDepth = 0;
    dropHint = false;
    if (e.dataTransfer?.files?.length) {
      addFiles(e.dataTransfer.files);
      ta?.focus();
    }
  }

  $effect(
    () => () => {
      dead = true;
      attachments.forEach((a) => URL.revokeObjectURL(a.previewUrl));
      stopMic(true);
      clearEscArm();
    },
  );

  // ---------- mic (Web Speech API; hidden when unsupported) ----------
  interface SRResultLike {
    isFinal: boolean;
    0: { transcript: string };
  }
  interface SRLike {
    lang: string;
    continuous: boolean;
    interimResults: boolean;
    start(): void;
    stop(): void;
    abort(): void;
    onresult: ((e: { resultIndex: number; results: { length: number; [i: number]: SRResultLike } }) => void) | null;
    onend: (() => void) | null;
    onerror: ((e: { error?: string }) => void) | null;
  }
  type SRCtor = new () => SRLike;
  const SR: SRCtor | undefined =
    typeof window === 'undefined'
      ? undefined
      : (
          window as unknown as {
            SpeechRecognition?: SRCtor;
            webkitSpeechRecognition?: SRCtor;
          }
        ).SpeechRecognition ??
        (window as unknown as { webkitSpeechRecognition?: SRCtor }).webkitSpeechRecognition;

  let micOn = $state(false);
  let rec: SRLike | null = null;
  let micStopRequested = false;
  let micRetry: ReturnType<typeof setTimeout> | undefined;

  function startMic(): void {
    if (!SR || micOn) return;
    const r = new SR();
    r.lang = navigator.language || 'en-US';
    r.continuous = true;
    r.interimResults = true;
    const base = value.trim();
    let finals = '';
    let interim = '';
    micStopRequested = false;
    r.onresult = (e) => {
      for (let i = e.resultIndex; i < e.results.length; i++) {
        const res = e.results[i];
        if (res.isFinal) finals += res[0].transcript + ' ';
        else interim = res[0].transcript;
      }
      const spoken = `${finals}${interim}`.replace(/\s+/g, ' ').trim();
      value = base ? `${base} ${spoken}`.replace(/\s+/g, ' ') : spoken;
    };
    r.onend = () => {
      if (!micStopRequested) {
        // browsers stop recognition on silence — resume
        micRetry = setTimeout(() => {
          try {
            if (!micStopRequested) r.start();
          } catch {
            /* already started */
          }
        }, 300);
      }
    };
    r.onerror = (e) => {
      if (e?.error === 'not-allowed' || e?.error === 'service-not-allowed') {
        micStopRequested = true;
        micOn = false;
        rec = null;
        toast('Microphone permission denied', 'error');
      }
    };
    try {
      r.start();
      rec = r;
      micOn = true;
    } catch {
      toast('Could not start microphone', 'error');
    }
  }

  function stopMic(abort = false): void {
    micStopRequested = true;
    micOn = false;
    if (micRetry !== undefined) clearTimeout(micRetry);
    if (rec) {
      if (abort) rec.abort();
      else rec.stop();
      rec.onresult = null;
      rec.onend = null;
      rec.onerror = null;
      rec = null;
    }
  }

  function toggleMic(): void {
    if (micOn) stopMic();
    else startMic();
  }

  // ---------- KB collections (📚 toggle; selection on chat.params via PATCH) ----------
  // Hidden when GET /api/kb 404s (endpoint absent on this build). An OK-but-
  // empty list still shows the toggle with the "No collections yet" hint.
  let kb = $state<KbCollection[] | null>(null);
  let kbOpen = $state(false);
  let kbRoot = $state<HTMLDivElement | null>(null);
  const kbSelected = $derived(kbIdsFromChat(chat));

  $effect(() => {
    void listKbCached().then(
      (rows) => (kb = rows),
      () => (kb = null),
    );
  });

  function toggleKbCollection(cid: string): void {
    if (!chat) return;
    const sel = kbSelected.includes(cid) ? kbSelected.filter((x) => x !== cid) : [...kbSelected, cid];
    api
      .patchChat(chat.id, { params: withKbIds(chat.params, sel) })
      .then((c) => {
        onupdated?.(c);
        window.dispatchEvent(new CustomEvent('chatgo:chat-updated', { detail: { chat: c } }));
      })
      .catch((err: unknown) =>
        toast(`Knowledge collections not saved: ${String((err as Error)?.message ?? err)}`, 'error'),
      );
  }

  function gotoKnowledge(e: MouseEvent): void {
    e.preventDefault();
    kbOpen = false;
    navigate('/knowledge');
  }

  $effect(() => {
    if (!kbOpen) return;
    const onDoc = (e: MouseEvent) => {
      if (kbRoot && !kbRoot.contains(e.target as Node)) kbOpen = false;
    };
    const onKey = (e: KeyboardEvent) => {
      // don't steal Esc while the slash menu is being driven from the textarea
      if (e.key === 'Escape' && !(e.target instanceof HTMLTextAreaElement)) {
        e.stopPropagation();
        kbOpen = false;
      }
    };
    document.addEventListener('click', onDoc, true);
    document.addEventListener('keydown', onKey, true);
    return () => {
      document.removeEventListener('click', onDoc, true);
      document.removeEventListener('keydown', onKey, true);
    };
  });

  // ---------- slash prompts ('/' popover over GET /api/prompts) ----------
  let prompts = $state<PromptEntry[]>([]);
  let promptsFetched = false;
  let promptsLoading = $state(false);
  let promptsAvailable = $state(true); // 404 → false: never show the popover
  let slashOpen = $state(false);
  let slashQuery = $state('');
  let slashIndex = $state(0);
  let slashDismissed = $state<string | null>(null); // value when Esc closed it

  const slashFiltered = $derived(filterPrompts(prompts, slashQuery));
  $effect(() => {
    void slashFiltered.length;
    slashIndex = 0;
  });

  function loadPrompts(): void {
    if (promptsFetched || promptsLoading || !promptsAvailable) return;
    promptsLoading = true;
    listPromptsCached().then(
      (rows) => {
        prompts = rows;
        promptsFetched = true;
      },
      (err: unknown) => {
        if ((err as { status?: number })?.status === 404) promptsAvailable = false;
        slashOpen = false;
      },
    ).finally(() => (promptsLoading = false));
  }

  /** Recompute popover visibility from value + caret (single-line guard). */
  function refreshSlash(): void {
    const v = value;
    if (slashDismissed !== null && !v.startsWith(slashDismissed)) slashDismissed = null;
    const caret = ta ? ta.selectionStart : v.length;
    const ok =
      promptsAvailable &&
      v.startsWith('/') &&
      !v.slice(0, caret).includes('\n') &&
      slashDismissed !== v;
    if (!ok) {
      slashOpen = false;
      return;
    }
    slashQuery = v.slice(1, caret);
    loadPrompts();
    slashOpen = true;
  }

  function pickPrompt(p: PromptEntry): void {
    value = p.content;
    slashOpen = false;
    slashDismissed = null;
    requestAnimationFrame(() => {
      ta?.focus();
      ta?.setSelectionRange(value.length, value.length);
    });
  }

  /** Returns true when the key belongs to the slash popover. */
  function handleSlashKey(e: KeyboardEvent): boolean {
    const n = slashFiltered.length;
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (n) slashIndex = (slashIndex + (e.key === 'ArrowDown' ? 1 : n - 1)) % n;
      return true;
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      slashDismissed = value;
      slashOpen = false;
      return true;
    }
    if (e.key === 'Tab' && n) {
      e.preventDefault();
      pickPrompt(slashFiltered[slashIndex]);
      return true;
    }
    if (e.key === 'Enter' && n && !e.shiftKey && !e.metaKey && !e.ctrlKey) {
      e.preventDefault();
      pickPrompt(slashFiltered[slashIndex]);
      return true;
    }
    return false;
  }
</script>

<div style="background:var(--bg)" aria-label="Message composer">
  <div class="mx-auto w-full max-w-[48rem] px-4 pb-2.5 pt-1">
    {#if queue.length}
      <!-- queued sends (Enter mid-stream) — auto-fired in order when the
           current stream settles; each item removable -->
      <div class="mb-1.5 flex flex-col gap-1" role="list" aria-label="Queued messages">
        <p class="px-1.5 text-[11px] font-medium uppercase tracking-wide" style="color:var(--faint, #6e6e6e)">
          Queued · {queue.length}
        </p>
        {#each queue as item, i (i)}
          <!-- svelte-ignore a11y_no_noninteractive_element_interactions, a11y_no_static_element_interactions -->
          <div
            class="qrow"
            class:qtarget={dragIdx >= 0 && dragIdx !== i && dropIdx === i}
            role="listitem"
            draggable="true"
            ondragstart={(e) => {
              dragIdx = i;
              // Firefox refuses to start a drag without payload on the bus
              e.dataTransfer?.setData('text/plain', String(i));
            }}
            ondragover={(e) => {
              e.preventDefault();
              dropIdx = i;
            }}
            ondrop={(e) => {
              e.preventDefault();
              if (dragIdx >= 0 && dragIdx !== i) onreorderqueue?.(dragIdx, i);
              dragIdx = -1;
              dropIdx = -1;
            }}
            ondragend={() => {
              dragIdx = -1;
              dropIdx = -1;
            }}
          >
            <button type="button" class="qtext" title="Edit in composer" onclick={() => oneditqueued?.(i)}>
              <span class="min-w-0 flex-1 truncate text-[13px]" style="color:var(--text)">{item.body.content}</span>
            </button>
            {#if item.body.images?.length}
              <span class="qimg" title={item.labels.join(', ')}>
                <ImageIcon size={11} />
                {item.body.images.length}
              </span>
            {/if}
            <button
              type="button"
              class="attx"
              title="Remove from queue"
              aria-label="Remove queued message"
              onclick={() => onremovequeued?.(i)}
            >
              <X size={12} />
            </button>
          </div>
        {/each}
      </div>
    {/if}
    <!-- svelte-ignore a11y_no_noninteractive_element_interactions, a11y_no_static_element_interactions -->
    <div
      class="pill"
      class:dragging
      class:temp={temporary}
      ondragover={(e) => {
        e.preventDefault();
        dragging = true;
      }}
      ondragleave={() => (dragging = false)}
      ondrop={onDrop}
    >
      {#if attachments.length}
        <!-- attachment chips inside the pill, above the textarea (§6) -->
        <div class="mb-1.5 flex flex-col items-start gap-1.5">
          {#each attachments as a (a.id)}
            <div class="att">
              {#if a.previewUrl}
                <img src={a.previewUrl} alt={a.name} />
              {:else}
                <FileText size={20} style="color:var(--muted); flex:none" />
              {/if}
              <span class="attname">{a.name}</span>
              {#if a.status === 'uploading'}
                <LoaderCircle size={13} class="animate-spin" style="color:var(--muted); flex:none" />
                <span class="attprog">{a.progress ?? 0}%</span>
              {:else if a.status === 'error'}
                <button
                  type="button"
                  class="attr"
                  title="Retry upload"
                  aria-label="Retry upload"
                  onclick={() => uploadAtt(a)}
                >
                  <RotateCw size={12} />
                </button>
              {/if}
              <button type="button" class="attx" title="Remove" aria-label="Remove {a.name}" onclick={() => removeAttachment(a)}>
                <X size={12} />
              </button>
            </div>
          {/each}
        </div>
      {/if}

      {#if slashOpen}
        <SlashPrompts
          items={slashFiltered}
          active={slashIndex}
          loading={promptsLoading}
          onpick={pickPrompt}
          onhover={(i) => (slashIndex = i)}
        />
      {/if}

      <textarea
        bind:this={ta}
        bind:value={value}
        rows="1"
        placeholder={busy ? 'Queue a message…' : searchOn ? 'Ask — the web will be searched first' : 'Ask anything'}
        class="w-full resize-none overflow-y-auto bg-transparent px-1 py-0.5 text-base leading-[1.6] outline-none"
        style="color:var(--text)"
        aria-label="Message"
        onkeydown={onKeydown}
        oninput={() => queueMicrotask(refreshSlash)}
        onkeyup={onKeyup}
        onblur={() => (slashOpen = false)}
        onpaste={onPaste}></textarea>

      <!-- inner bottom row: attach · search · model … mic · send/stop (§6) -->
      <div class="mt-0.5 flex items-center gap-0.5">
        <input
          bind:this={fileInput}
          type="file"
          accept={`image/png,image/jpeg,image/webp,image/gif,${TEXT_ACCEPT}`}
          multiple
          class="hidden"
          onchange={(e) => {
            const inp = e.currentTarget;
            if (inp.files?.length) addFiles(inp.files);
            inp.value = '';
          }}
        />
        <IconButton title="Attach images (max 4, 20 MB)" onclick={() => fileInput?.click()}>
          <Plus size={16} />
        </IconButton>
        <!-- model picker: compact trigger anchored at the footer's bottom-left -->
        <ModelPicker {chat} {onupdated} {compare} {oncompare} />
        <!-- web search: OWUI labeled pill (shows only when the server has a
             SearXNG backend configured — see SearchToggle) -->
        {#if capabilities.search}
          <SearchToggle bind:checked={searchOn} />
        {/if}
        {#if kb !== null}
          <!-- 📚 KB collections — multi-select persisted on chat.params -->
          <div bind:this={kbRoot} class="relative">
            <IconButton
              title="Knowledge collections"
              active={kbSelected.length > 0}
              onclick={() => (kbOpen = !kbOpen)}
            >
              <span class="globe">
                <BookOpen size={15} />
                {#if kbSelected.length}<span class="dot" aria-hidden="true"></span>{/if}
              </span>
            </IconButton>
            {#if kbOpen}
              <div class="kbpop" role="listbox" aria-label="Knowledge collections" aria-multiselectable="true">
                <div class="max-h-64 overflow-y-auto px-1 pt-1.5 pb-1">
                  {#each kb as c (c.id)}
                    <button
                      type="button"
                      class="kbrow"
                      class:sel={kbSelected.includes(c.id)}
                      role="option"
                      aria-selected={kbSelected.includes(c.id)}
                      onclick={() => toggleKbCollection(c.id)}
                    >
                      <span class="min-w-0 flex-1 truncate">{c.name || 'Untitled'}</span>
                      {#if kbSelected.includes(c.id)}
                        <Check size={14} style="flex:none; color:var(--acc, var(--accent))" />
                      {/if}
                    </button>
                  {:else}
                    <p class="px-3 py-3 text-xs" style="color:var(--muted)">No collections yet</p>
                  {/each}
                </div>
                <div class="kbfoot">
                  <a href="/knowledge" onclick={gotoKnowledge}>Manage knowledge →</a>
                </div>
              </div>
            {/if}
          </div>
        {/if}
        <div class="ml-auto flex items-center gap-1">
          <!-- temporary-chat switch (OWUI style): dashed pill + badge while on;
               ChatView owns the state and deletes the chat on leave -->
          <button
            type="button"
            role="switch"
            aria-checked={temporary}
            class="tempbtn"
            class:on={temporary}
            title="Temporary chat — deleted when you leave"
            onclick={() => ontemporary?.(!temporary)}
          >
            <span class="temptrack" aria-hidden="true"><span class="tempthumb"></span></span>
            {#if temporary}<span class="tempbadge">Temporary</span>{/if}
          </button>
          {#if SR}
            <IconButton title={micOn ? 'Stop dictation' : 'Dictate (Web Speech)'} active={micOn} onclick={toggleMic}>
              {#if micOn}<MicOff size={15} />{:else}<Mic size={15} />{/if}
            </IconButton>
          {/if}
          <IconButton title="Voice call" onclick={() => window.dispatchEvent(new Event('chatgo:voice-call'))}>
            <PhoneCall size={15} />
          </IconButton>
          <!-- stop circle appears mid-stream; the send circle keeps its
               up-arrow and queues while busy -->
          {#if busy}
            <button
              type="button"
              class="stopbtn"
              title={stopping ? 'Stopping…' : 'Stop generating'}
              aria-label={stopping ? 'Stopping generation' : 'Stop generating'}
              disabled={stopping}
              onclick={onstop}
            >
              {#if stopping}
                <LoaderCircle size={13} class="animate-spin" />
              {:else}
                <Square size={11} fill="currentColor" />
              {/if}
            </button>
          {/if}
          <button
            type="button"
            class="send"
            title={busy ? 'Queue message' : 'Send'}
            aria-label={busy ? 'Queue message' : 'Send message'}
            disabled={!canSend}
            onclick={doSend}
          >
            <ArrowUp size={16} />
          </button>
        </div>
      </div>
    </div>

    {#if dropHint}
      <!-- svelte-ignore a11y_no_noninteractive_element_interactions, a11y_no_static_element_interactions -->
      <div
        class="dropveil"
        ondragover={(e) => e.preventDefault()}
        ondrop={onVeilDrop}
      >
        <div class="dropcard">
          <Paperclip size={22} style="color:var(--acc, var(--accent, #ffffff))" />
          <p class="text-sm font-medium" style="color:var(--text)">Drop files to attach</p>
          <p class="text-xs" style="color:var(--muted)">images inline · text files ride inside the message</p>
        </div>
      </div>
    {/if}

    <p class="mt-1.5 px-1 text-[11px]" style="color:var(--faint, #6e6e6e)">
      {#if escHint}
        <!-- armed Esc: accent chip swaps the hint strip (auto-dismiss ~2.5s) -->
        <span class="eschip" role="status">Esc again to stop generating</span>
      {:else if busy}
        {sendEnter ? '↵ queue · ⇧↵ newline · ' : '⇧↵ newline · ⌘↵ queue · '}Esc stop · / focus
      {:else}
        {sendEnter ? '↵ send · ⇧↵ newline · ' : '⇧↵ send · '}⌘↵ send · / focus · ↑ edit · ? help
      {/if}
    </p>
  </div>
</div>

<ShortcutsHelp open={shortcutsOpen} onclose={() => (shortcutsOpen = false)} />

<style>
  /* OWUI composer container: rounded-3xl, --panel fill, backdrop-blur + the
     near-invisible hairline border (light black/8%, dark white/6%). Blur needs
     a translucent fill to read, so the bg keeps --panel but lets 6% through. */
  .pill {
    position: relative; /* anchors the slash-prompt popover */
    border-radius: 1.5rem; /* rounded-3xl */
    border: 1px solid rgb(0 0 0 / 0.08);
    padding: 10px 12px 8px;
    background: color-mix(in srgb, var(--panel, #2f2f2f) 94%, transparent);
    backdrop-filter: blur(12px);
    -webkit-backdrop-filter: blur(12px);
    box-shadow: var(--shadow-composer, 0 2px 12px rgb(0 0 0 / 0.25));
    transition: background 120ms ease;
  }
  :global(html.dark) .pill {
    border-color: rgb(255 255 255 / 0.06);
  }
  .pill:focus-within {
    /* slightly brighter on focus — no ring glow (§6) */
    background: color-mix(in srgb, var(--panel, #2f2f2f) 97%, white);
  }
  .pill.dragging {
    outline: 2px dashed color-mix(in srgb, var(--accent, #ffffff) 45%, transparent);
    outline-offset: 2px;
  }
  /* the pill's :focus-within bg-brighten IS the focus ring — the unlayered
     global :focus-visible rule must not double-ring the inner textarea */
  .pill textarea:focus-visible {
    outline: none;
  }
  /* temporary chat (OWUI): dashed frame while the mode is on */
  .pill.temp {
    border-style: dashed;
    border-color: color-mix(in srgb, var(--muted, #a8a8a8) 45%, transparent);
  }

  /* queued-send row: compact --panel-2 line above the composer; drag to
     reorder, click the text to hand it back to the composer */
  .qrow {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    border-radius: 0.625rem;
    background: var(--panel-2, #3a3a3a);
    padding: 0.3rem 0.4rem 0.3rem 0.65rem;
    cursor: grab;
  }
  .qrow.qtarget {
    outline: 1px dashed color-mix(in srgb, var(--acc, var(--accent, #ffffff)) 45%, transparent);
    outline-offset: 1px;
  }
  .qtext {
    display: flex;
    min-width: 0;
    flex: 1;
    align-items: center;
    padding: 0;
    border: 0;
    border-radius: 0.375rem;
    background: transparent;
    font: inherit;
    text-align: left;
    cursor: text;
    transition: background 120ms ease;
  }
  .qtext:hover {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .qimg {
    display: inline-flex;
    flex: none;
    align-items: center;
    gap: 0.2rem;
    padding: 0.05rem 0.35rem;
    border-radius: 999px;
    background: var(--panel, #2f2f2f);
    color: var(--muted, #a8a8a8);
    font-size: 0.625rem;
    font-variant-numeric: tabular-nums;
  }

  /* attachment chip: rounded-lg --panel-2 row, 28px thumb (§6) */
  .att {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    max-width: 100%;
    border-radius: 0.625rem;
    background: var(--panel-2, #3a3a3a);
    padding: 0.35rem 0.4rem 0.35rem 0.35rem;
  }
  .att img {
    width: 28px;
    height: 28px;
    flex: none;
    border-radius: 0.375rem;
    object-fit: cover;
    display: block;
  }
  .attname {
    min-width: 0;
    max-width: 16rem;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-size: 0.8125rem;
    color: var(--text);
  }
  .attx {
    display: inline-flex;
    flex: none;
    padding: 0.2rem;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--muted, #a8a8a8);
    cursor: pointer;
    transition:
      color 120ms ease,
      background 120ms ease;
  }
  .attx:hover {
    color: var(--text);
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .attprog {
    flex: none;
    font-size: 11px;
    font-variant-numeric: tabular-nums;
    color: var(--muted, #a8a8a8);
  }
  /* failed-chip retry: attx hover recipe, danger ink */
  .attr {
    display: inline-flex;
    flex: none;
    padding: 0.2rem;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--danger, #e5484d);
    cursor: pointer;
    transition: background 120ms ease;
  }
  .attr:hover {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  /* touch: the ✕/retry need a ~28px+ tap target (pointer:coarse only — the
     compact desktop padding stays) */
  @media (pointer: coarse) {
    .attx,
    .attr {
      padding: 0.5rem;
    }
  }

  /* web-search toggle: active state gets a tiny accent dot (§6) */
  .globe {
    position: relative;
    display: inline-flex;
  }
  .dot {
    position: absolute;
    right: -2px;
    bottom: -2px;
    width: 4px;
    height: 4px;
    border-radius: 999px;
    background: var(--acc, var(--accent, #ffffff));
  }

  /* KB collections popover: ModelPicker menu recipe (--panel r14 shadow-menu) */
  .kbpop {
    position: absolute;
    bottom: calc(100% + 8px);
    left: 0;
    z-index: 30;
    width: 18rem;
    min-width: 14rem;
    border-radius: 0.875rem;
    border: 0;
    background: var(--panel, #2f2f2f);
    box-shadow: var(--shadow-menu, 0 8px 28px rgb(0 0 0 / 0.45));
    overflow: hidden;
    animation: kb-pop 90ms ease-out;
  }
  .kbrow {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    width: 100%;
    padding: 0.4rem 0.65rem;
    border: 0;
    border-radius: 0.625rem;
    background: transparent;
    color: var(--text);
    font-size: 0.8125rem;
    text-align: left;
    cursor: pointer;
    transition: background 120ms ease;
  }
  .kbrow:hover,
  .kbrow.sel {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  .kbfoot {
    border-top: 1px solid var(--border, rgb(255 255 255 / 0.1));
    padding: 0.4rem 0.75rem;
  }
  .kbfoot a {
    font-size: 0.75rem;
    color: var(--acc, var(--accent, #ffffff));
    text-decoration: none;
  }
  .kbfoot a:hover {
    text-decoration: underline;
  }
  @keyframes kb-pop {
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
    .kbpop {
      animation: none;
    }
  }

  /* 32px send/stop circle: accent gradient, near-black glyph, 25% when
     disabled; hover brightens with an --acc-strong glow (FE-COLOR) */
  .send {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 2rem;
    height: 2rem;
    border-radius: 999px;
    border: 0;
    background: var(--acc-grad, var(--accent, #ffffff));
    color: var(--accent-fg, #0d0d0d);
    cursor: pointer;
    transition:
      opacity 120ms ease,
      filter 120ms ease,
      box-shadow 120ms ease;
  }
  .send:disabled {
    opacity: 0.25;
    cursor: not-allowed;
  }
  .send:hover:not(:disabled) {
    filter: brightness(1.08);
    box-shadow: 0 0 12px color-mix(in srgb, var(--acc-strong, var(--accent)) 55%, transparent);
  }

  /* mid-stream stop circle: quiet --panel-2 sibling left of send */
  .stopbtn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 2rem;
    height: 2rem;
    border-radius: 999px;
    border: 0;
    background: var(--panel-2, #3a3a3a);
    color: var(--text);
    cursor: pointer;
    transition:
      background 120ms ease,
      color 120ms ease;
  }
  .stopbtn:hover {
    /* opaque mix — translucent --fill-hover over the composer pill made the
       button visually vanish on hover */
    background: color-mix(in srgb, var(--panel-2, #3a3a3a), var(--text) 14%);
    color: var(--accent, #ffffff);
  }
  .stopbtn:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .stopbtn:disabled:hover {
    background: var(--panel-2, #3a3a3a);
    color: var(--text);
  }

  /* temporary-chat switch (footer): mini track + on-state accent badge */
  .tempbtn {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    height: 1.75rem;
    padding: 0 0.45rem;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--muted, #a8a8a8);
    font-size: 0.75rem;
    cursor: pointer;
    transition:
      background 120ms ease,
      color 120ms ease;
  }
  .tempbtn:hover {
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
    color: var(--text);
  }
  .tempbtn:focus-visible {
    outline: 2px solid color-mix(in srgb, var(--acc, var(--accent)) 60%, transparent);
    outline-offset: 1px;
  }
  .tempbtn.on {
    color: var(--acc, var(--accent, #ffffff));
  }
  .temptrack {
    display: inline-flex;
    align-items: center;
    width: 1.55rem;
    height: 0.9rem;
    flex: none;
    border-radius: 999px;
    background: var(--panel-2, #3a3a3a);
    padding: 0 2px;
    transition: background 150ms ease;
  }
  .tempbtn.on .temptrack {
    background: var(--acc, var(--accent, #ffffff));
  }
  .tempthumb {
    width: 0.7rem;
    height: 0.7rem;
    border-radius: 999px;
    background: #fff;
    /* the off-state track is light gray in the light theme — hairline keeps
       the white knob readable there */
    border: 1px solid rgb(0 0 0 / 0.12);
    box-shadow: 0 1px 2px rgb(0 0 0 / 0.4);
    transition: transform 150ms ease;
  }
  .tempbtn.on .tempthumb {
    transform: translateX(0.6rem);
  }
  .tempbadge {
    padding: 0.05rem 0.45rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--acc, var(--accent, #ffffff)) 16%, transparent);
    color: var(--acc, var(--accent, #ffffff));
    font-size: 0.6875rem;
    font-weight: 600;
    letter-spacing: 0.02em;
  }

  /* armed-Esc hint chip (quiet accent fill, pill, swaps in on the hint strip) */
  .eschip {
    display: inline-block;
    padding: 0.05rem 0.5rem;
    border-radius: 999px;
    background: color-mix(in srgb, var(--acc, var(--accent, #ffffff)) 16%, transparent);
    color: var(--acc, var(--accent, #ffffff));
    animation: esc-hint-in 120ms ease-out;
  }
  @keyframes esc-hint-in {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .eschip {
      animation: none;
    }
  }

  /* whole-window file-drop veil */
  .dropveil {
    position: fixed;
    inset: 0;
    z-index: 50;
    display: flex;
    align-items: center;
    justify-content: center;
    background: color-mix(in srgb, var(--bg) 72%, transparent);
    backdrop-filter: blur(2px);
    -webkit-backdrop-filter: blur(2px);
    animation: veil-in 120ms ease-out;
  }
  .dropcard {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.45rem;
    padding: 2rem 2.75rem;
    border-radius: 1rem;
    border: 2px dashed color-mix(in srgb, var(--acc, var(--accent, #ffffff)) 45%, transparent);
    background: color-mix(in srgb, var(--panel, #2f2f2f) 88%, transparent);
    box-shadow: var(--shadow-menu, 0 8px 28px rgb(0 0 0 / 0.45));
    text-align: center;
  }
  @keyframes veil-in {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .dropveil {
      animation: none;
    }
  }
</style>
