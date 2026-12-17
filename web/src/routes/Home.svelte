<script lang="ts">
  // Home route '/' — ChatGPT new-chat moment (docs/DESIGN-POLISH.md §4):
  // centered greeting + pill composer (§6) + quiet suggestion pills.
  // Sending creates a chat via api-shell.startChat, stashes the prompt
  // (takePendingPrompt) and navigates to /c/{id} for ChatView (FE-chat) to
  // auto-send. See docs/FE-SHELL-UI.md.
  import type { ModelEntry } from '$lib/api';
  import { navigate } from '$lib/router.svelte.js';
  import { session } from '$lib/session.svelte.js';
  import { ApiError } from '$lib/api';
  import { push } from '$lib/toast.svelte.js';
  import {
    getHomeModel,
    setHomeModel,
    getSendOnEnter,
    startChat,
    PREFS_EVENT,
  } from '$lib/api-shell';
  import EmptyState from '$lib/ui/EmptyState.svelte';
  import Skeleton from '$lib/ui/Skeleton.svelte';
  import Dropdown from '$lib/ui/Dropdown.svelte';
  import MenuItem from '$lib/ui/MenuItem.svelte';
  import SlashPrompts from '$lib/chat/SlashPrompts.svelte';
  import SearchToggle from '$lib/chat/SearchToggle.svelte';
  import { lsGet, lsSet, LS_KEYS } from '$lib/chatview-api';
  import { capabilities } from '$lib/chat/state.svelte.js';
  import {
    listPromptsCached,
    filterPrompts,
    type PromptEntry,
  } from '$lib/chat-features-api';
  import { hueColor } from '$lib/hue';
  import {
    isLikelyChatModel,
    matchesQuery,
    models as modelStore,
    loadModels,
    pickerModels,
    refreshModels,
  } from '$lib/chat/state.svelte.js';
  import {
    modelPrefs,
    load as loadModelPrefs,
    setDefault,
  } from '$lib/chat/model-prefs.svelte.js';
  import { ArrowUp, ChevronDown, Clock, GitCompare, LoaderCircle } from 'lucide-svelte';
  import { firstName } from '$lib/ui/chat-grouping';

  // Home motto (OWUI's "instance mottos", client-side): one greeting per day,
  // rotated from a small list and personalized with the user's first name.
  const MOTTOS = [
    'What can I help with?',
    'Where should we begin?',
    'What are we building today?',
    'Ask me anything.',
    'Fresh context window, fresh start.',
    'Let’s make something useful.',
    'Two thoughts enter, one answer leaves.',
    'The model is ready. Are you?',
  ] as const;
  const motto = $derived.by(() => {
    const d = new Date();
    const seed = d.getFullYear() * 372 + d.getMonth() * 31 + d.getDate();
    const base = MOTTOS[seed % MOTTOS.length];
    const who = user?.name ? firstName(user.name) : '';
    return who && base.endsWith('.') ? `${base.slice(0, -1)}, ${who}.` : base;
  });

  const user = $derived(session.user);
  const pending = $derived(user?.role === 'pending');

  const keyOf = (m: ModelEntry) => `${m.provider_id}:${m.model_id}`;

  // Shared chat model store (GET /api/models) — same list ModelPicker and the
  // ⌘K palette read; refreshed in place by the `chatgo:models-changed` bus
  // and on menu open, so no local copy is kept.
  const models = $derived(modelStore.items);
  const modelsLoading = $derived(modelStore.loading && !modelStore.items.length);
  // localStorage fast-path/offline fallback; the server default_model (once
  // loaded) and the chat-heuristic first pick layer on top in the resolver.
  let selectedId = $state(getHomeModel());
  // Compare armed on Home (⇄ in the model dropdown): survives into the chat
  // being created via the pending-prompt handoff (ChatView arms its picker-⇄
  // from it before the first auto-send).
  let homeCompare = $state<{ provider_id: string; model_id: string } | null>(null);
  const homeCompareName = $derived.by(() => {
    const cmp = homeCompare;
    if (!cmp) return '';
    return (
      models.find((x) => x.provider_id === cmp.provider_id && x.model_id === cmp.model_id)?.display ||
      cmp.model_id
    );
  });
  let userPicked = false; // stop the resolver from overriding an explicit pick
  let modelFilter = $state('');
  let showAllModels = $state(false); // lifts the chat heuristic for the session
  const model = $derived(
    models.find((m) => keyOf(m) === selectedId) ?? models.find((m) => isLikelyChatModel(m)) ?? models[0],
  );

  /** Flat picker list: hidden + non-chat filtered, then the filter text. */
  const pickerList = $derived.by(() => {
    const { models: list, hiddenByHeuristic } = pickerModels(models, { showAll: showAllModels });
    const f = modelFilter.trim();
    return {
      list: f ? list.filter((m) => matchesQuery(m, f)) : list,
      hiddenByHeuristic,
    };
  });

  let draft = $state('');
  let sending = $state(false);
  // OWUI web-search pill (first message carries it). Sticky: survives chat
  // handoff and reloads via the shared composer-search key (Composer.svelte).
  let searchOn = $state(lsGet(LS_KEYS.composerSearch) === '1');
  $effect(() => {
    lsSet(LS_KEYS.composerSearch, searchOn ? '1' : '0');
  });
  let sendOnEnter = $state(getSendOnEnter());
  let ta = $state<HTMLTextAreaElement | undefined>();

  const suggestions = [
    {
      title: 'Explain a concept',
      hint: 'Break something down simply',
      prompt: 'Explain how HTTPS and TLS certificates work, as if I know basic networking but no crypto.',
    },
    {
      title: 'Draft an email',
      hint: 'Tone and length adjustable',
      prompt: 'Draft a friendly email asking my project team for a two-day deadline extension, with a short reason and a new proposed date.',
    },
    {
      title: 'Debug code',
      hint: 'Paste it in and go',
      prompt: 'This function is not behaving as expected — walk me through what could be wrong and how to fix it:\n\n',
    },
  ];

  $effect(() => {
    if (!user || pending) return;
    void loadModelPrefs(); // idempotent; shares the app-boot fetch
    void loadModels(); // shared store; fresh via the event bus + open-refresh
  });

  // Default-model resolution chain: server default_model (once loaded and
  // still existing) wins → valid chatgo:home-model (fast path / offline
  // fallback) → first CHAT model → first model. Re-runs when either list or
  // prefs land; stays out of the way after an explicit pick this session.
  $effect(() => {
    void modelPrefs.loaded;
    if (!models.length || userPicked) return;
    const has = (k: string) => (k && models.some((m) => keyOf(m) === k) ? k : '');
    const dm = has(modelPrefs.defaultModel);
    if (dm) {
      if (selectedId !== dm) {
        selectedId = dm;
        setHomeModel(dm); // keep the offline fast-path in sync
      }
      return;
    }
    if (!has(selectedId)) {
      const first = models.find((m) => isLikelyChatModel(m)) ?? models[0];
      selectedId = keyOf(first);
    }
  });

  $effect(() => {
    const onPrefs = () => (sendOnEnter = getSendOnEnter());
    window.addEventListener(PREFS_EVENT, onPrefs);
    return () => window.removeEventListener(PREFS_EVENT, onPrefs);
  });

  // autosize the pill textarea, 1 → 10 lines (§6)
  $effect(() => {
    void draft;
    if (!ta) return;
    ta.style.height = 'auto';
    ta.style.height = `${Math.min(ta.scrollHeight, 240)}px`;
  });

  function pickModel(m: ModelEntry) {
    userPicked = true;
    selectedId = keyOf(m);
    setHomeModel(selectedId);
    void setDefault(selectedId); // server-side default (fire-and-forget)
    // main model == compare peer is a no-op pair: drop the armed compare
    if (homeCompare && `${homeCompare.provider_id}:${homeCompare.model_id}` === selectedId)
      homeCompare = null;
    ta?.focus();
  }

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
    listPromptsCached()
      .then(
        (rows) => {
          prompts = rows;
          promptsFetched = true;
        },
        (err: unknown) => {
          if ((err as { status?: number })?.status === 404) promptsAvailable = false;
          slashOpen = false;
        },
      )
      .finally(() => (promptsLoading = false));
  }

  /** Recompute popover visibility from draft + caret (single-line guard). */
  function refreshSlash(): void {
    const v = draft;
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
    draft = p.content;
    slashOpen = false;
    slashDismissed = null;
    requestAnimationFrame(() => {
      ta?.focus();
      ta?.setSelectionRange(draft.length, draft.length);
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
      slashDismissed = draft;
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

  function onKeyup(e: KeyboardEvent): void {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp' || e.key === 'Escape') return;
    refreshSlash();
  }

  function useSuggestion(prompt: string) {
    draft = prompt;
    ta?.focus();
    // put the caret at the end
    requestAnimationFrame(() => ta?.setSelectionRange(draft.length, draft.length));
  }

  async function send() {
    const text = draft.trim();
    if (!text || sending) return;
    sending = true;
    slashOpen = false;
    slashDismissed = null;
    try {
      const chat = await startChat(text, model, searchOn, homeCompare ?? undefined);
      navigate(`/c/${chat.id}`);
    } catch (e) {
      push(e instanceof ApiError ? e.message : 'Could not start chat', 'error');
    } finally {
      sending = false;
    }
  }

  function onKeydown(e: KeyboardEvent) {
    if (slashOpen && handleSlashKey(e)) return;
    if (e.key !== 'Enter') return;
    const wantSend = sendOnEnter ? !e.shiftKey : e.metaKey || e.ctrlKey;
    if (wantSend) {
      e.preventDefault();
      void send();
    }
  }
</script>

<section class="h-full overflow-y-auto" style="background:var(--bg)">
  <div class="mx-auto flex min-h-full w-full max-w-[48rem] flex-col px-5 py-10 sm:py-14">
    {#if !session.ready}
      <div class="flex flex-1 flex-col items-center justify-center gap-4">
        <Skeleton w="18rem" h="1.875rem" rounded="0.75rem" />
        <Skeleton w="100%" h="6rem" rounded="26px" />
      </div>
    {:else if pending}
      <div class="flex flex-1 items-center justify-center">
        <EmptyState title="Your account is awaiting approval" description="You’ll get access to chats as soon as an administrator approves you.">
          {#snippet icon()}<Clock class="size-5" />{/snippet}
        </EmptyState>
      </div>
    {:else}
      <div class="-mt-[6vh] flex flex-1 flex-col justify-center">
        <!-- greeting (§4) -->
        <!-- greeting (§4) — rotating motto, gradient-flashed but quiet (§4.1) -->
        <h1 class="motto text-center text-[30px] font-semibold tracking-tight">{motto}</h1>

        <!-- pill composer (§6) -->
        <div class="composer relative mt-7">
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
            bind:value={draft}
            rows={1}
            placeholder="Ask anything"
            aria-label="Message"
            class="max-h-60 w-full resize-none bg-transparent px-2.5 pb-2 pt-1.5 text-base text-[var(--text)] outline-none placeholder:text-[var(--faint)]"
            onkeydown={onKeydown}
            oninput={() => queueMicrotask(refreshSlash)}
            onkeyup={onKeyup}
            onblur={() => (slashOpen = false)}
          ></textarea>
          <div class="flex items-center justify-between gap-2 px-1 pb-1">
            <div class="flex min-w-0 items-center gap-2">
              <Dropdown
                label="Choose a model"
                align="start"
                disabled={modelsLoading || models.length === 0}
                buttonClass="flex h-8 min-w-0 max-w-56 items-center gap-1 rounded-full px-2.5 text-[13px] text-[var(--muted)] transition-colors hover:bg-[var(--panel-2)] hover:text-[var(--text)] focus-visible:outline-2 focus-visible:-outline-offset-1 focus-visible:outline-[color-mix(in_srgb,var(--acc)_60%,transparent)] disabled:pointer-events-none disabled:opacity-50"
              >
                <span class="truncate">{modelsLoading ? 'Loading models…' : model ? model.display || model.model_id : 'no models configured'}</span>
                {#if homeCompare}
                  <GitCompare class="size-3 shrink-0" style="color:var(--acc)" aria-hidden="true" />
                  <span class="shrink truncate" style="color:var(--acc)">{homeCompareName}</span>
                {/if}
                <ChevronDown class="size-3.5 shrink-0" />
                {#snippet items({ close })}
                  <div class="border-b px-1 pb-1.5 pt-0.5" style="border-color:var(--border)">
                    <!-- Dropdown focuses [data-autofocus] on open ⇒ this doubles as the
                         fresh-on-open hook: silent re-GET so admin model changes land
                         without a reload (stable {#each} keys keep menu + filter text). -->
                    <input
                      type="text"
                      bind:value={modelFilter}
                      data-autofocus
                      class="w-full bg-transparent px-1.5 text-[13px] outline-none placeholder:text-[var(--faint)]"
                      style="color:var(--text)"
                      placeholder="Filter models…"
                      aria-label="Filter models"
                      onfocus={() => void refreshModels()}
                    />
                  </div>
                  {#if !pickerList.list.length}
                    <p class="px-2.5 py-2 text-xs text-[var(--muted)]">No match.</p>
                  {/if}
                  {#each pickerList.list as m (keyOf(m))}
                    {@const isMain = m.provider_id === model?.provider_id && m.model_id === model?.model_id}
                    {@const isCmp =
                      !!homeCompare && homeCompare.provider_id === m.provider_id && homeCompare.model_id === m.model_id}
                    <div class="flex items-center">
                      <MenuItem selected={isMain} onclick={() => pickModel(m)} {close} class="min-w-0 flex-1">
                        {#snippet icon()}<span class="mdot" style="background:{hueColor(m.provider_id)}" aria-hidden="true"></span>{/snippet}
                        <span class="flex min-w-0 items-baseline gap-1.5">
                          <span class="shrink truncate">{m.display || m.model_id}</span>
                          {#if m.display && m.display !== m.model_id}
                            <span class="truncate text-[11px] text-[var(--faint)]">{m.model_id}</span>
                          {/if}
                        </span>
                      </MenuItem>
                      <!-- ⇄ always visible: arm compare (first answer also
                           runs on this model); click again to clear -->
                      <button
                        type="button"
                        class="cmpbtn"
                        class:on={isCmp}
                        disabled={isMain}
                        aria-label={isMain
                          ? 'Already the chat model'
                          : isCmp
                            ? 'Stop comparing with this model'
                            : 'Compare: also answer every turn with this model'}
                        aria-pressed={isCmp}
                        title={isMain
                          ? 'Already the chat model'
                          : isCmp
                            ? 'Stop comparing with this model'
                            : 'Also answer every turn with this model'}
                        onclick={() =>
                          (homeCompare = isCmp
                            ? null
                            : { provider_id: m.provider_id, model_id: m.model_id })}
                      >
                        <GitCompare size={13} fill={isCmp ? 'currentColor' : 'none'} />
                      </button>
                    </div>
                  {/each}
                  {#if homeCompare}
                    <button
                      type="button"
                      class="mt-0.5 flex h-8 w-full items-center gap-2 rounded-lg px-2.5 text-left text-xs text-[var(--acc)] transition-colors hover:bg-[var(--fill-hover)]"
                      onclick={() => (homeCompare = null)}
                    >
                      <GitCompare size={12} class="shrink-0" />
                      Comparing — first answer also runs on {homeCompareName}. Click to stop.
                    </button>
                  {/if}
                  {#if pickerList.hiddenByHeuristic > 0}
                    <button
                      type="button"
                      class="mt-0.5 flex h-8 w-full items-center rounded-lg px-2.5 text-left text-xs text-[var(--acc)] transition-colors hover:bg-[var(--fill-hover)]"
                      onclick={() => (showAllModels = true)}
                    >
                      Show {pickerList.hiddenByHeuristic} other model{pickerList.hiddenByHeuristic === 1 ? '' : 's'}
                      (embeddings, audio, images…)
                    </button>
                  {/if}
                {/snippet}
              </Dropdown>
              {#if capabilities.search}
                <SearchToggle bind:checked={searchOn} />
              {/if}
              <span class="hidden truncate text-xs text-[var(--faint)] sm:inline">
                {sendOnEnter ? '↵ send · ⇧↵ newline' : '⌘↵ send'}
              </span>
            </div>
            <button
              type="button"
              class="send"
              aria-label="Send message"
              disabled={!draft.trim() || sending}
              onclick={() => void send()}
            >
              {#if sending}
                <LoaderCircle class="size-4 animate-spin" />
              {:else}
                <ArrowUp class="size-4" />
              {/if}
            </button>
          </div>
        </div>

        <!-- suggestion pills (§4) -->
        <div class="mt-5 flex flex-wrap justify-center gap-2">
          {#each suggestions as s (s.title)}
            <button
              type="button"
              class="sug"
              aria-label="{s.title} — {s.hint}"
              onclick={() => useSuggestion(s.prompt)}
            >
              {s.title}
            </button>
          {/each}
        </div>

        <p class="mt-10 text-center text-[11px] text-[var(--faint)]">
          ⌘B sidebar · ⌘N new chat · ⌘K palette (FE-extra)
        </p>
      </div>
    {/if}
  </div>
</section>

<style>
  /* ChatGPT composer pill (§6): panel fill, 26px radius, soft shadow, no border */
  .composer {
    background: var(--panel);
    border-radius: 26px;
    padding: 10px 12px 8px;
    box-shadow: var(--shadow-composer);
    transition: background-color 0.15s ease;
  }
  .composer:focus-within {
    background: color-mix(in srgb, var(--panel), var(--text) 6%);
  }
  .send {
    display: grid;
    place-items: center;
    width: 32px;
    height: 32px;
    flex-shrink: 0;
    border: 0;
    border-radius: 999px;
    background: var(--acc-grad, var(--accent));
    color: var(--accent-fg);
    cursor: pointer;
    transition:
      opacity 0.12s ease,
      filter 0.12s ease,
      box-shadow 0.12s ease;
  }
  .send:disabled {
    opacity: 0.25;
    cursor: default;
  }
  /* FE-COLOR: hover brightens the accent gradient with a soft glow */
  .send:hover:not(:disabled) {
    filter: brightness(1.08);
    box-shadow: 0 0 12px color-mix(in srgb, var(--acc-strong, var(--accent)) 55%, transparent);
  }
  /* deterministic provider-hue dot in the model menu (FE-COLOR) */
  .mdot {
    display: block;
    width: 8px;
    height: 8px;
    border-radius: 999px;
  }
  .send:focus-visible {
    outline: 2px solid color-mix(in srgb, var(--acc) 60%, transparent);
    outline-offset: 2px;
  }
  .sug {
    border: 0;
    border-radius: 999px;
    background: var(--panel);
    color: var(--muted);
    padding: 0.5rem 0.875rem;
    font-size: 0.875rem;
    cursor: pointer;
    transition:
      background-color 0.12s ease,
      color 0.12s ease;
  }
  .sug:hover {
    background: var(--panel-2);
    color: var(--text);
  }
  .sug:focus-visible {
    outline: 2px solid color-mix(in srgb, var(--acc) 60%, transparent);
    outline-offset: 2px;
  }
  /* rotating greeting: quiet accent gradient wash on the active word */
  .motto {
    background: var(--acc-grad);
    -webkit-background-clip: text;
    background-clip: text;
    color: transparent;
    -webkit-text-fill-color: transparent;
  }
  @media (prefers-reduced-motion: reduce) {
    .motto {
      color: var(--text);
      -webkit-text-fill-color: currentColor;
      background: none;
    }
  }
  /* always-visible ⇄ in the model dropdown (mirrors ModelPicker): quiet →
     hover → accent while armed; disabled on the chat model's own row */
  .cmpbtn {
    display: inline-flex;
    flex: none;
    margin-right: 0.4rem;
    padding: 0.25rem;
    border: 0;
    border-radius: 0.5rem;
    background: transparent;
    color: var(--muted);
    opacity: 0.55;
    cursor: pointer;
    transition: background 120ms ease, color 120ms ease, opacity 120ms ease;
  }
  .cmpbtn:hover {
    background: var(--panel-2);
    color: var(--text);
    opacity: 1;
  }
  .cmpbtn.on {
    color: var(--acc);
    opacity: 1;
  }
  .cmpbtn:disabled {
    opacity: 0.25;
    cursor: default;
  }
  .cmpbtn:disabled:hover {
    background: transparent;
    color: var(--muted);
  }
</style>
