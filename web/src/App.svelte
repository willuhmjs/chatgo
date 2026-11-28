<script lang="ts">
  // App shell (FE-shell): sidebar + mobile top bar + routed main area + global
  // toasts/confirm. Scaffold-owned wiring (theme/shortcuts/session/router/toast
  // stack) is kept intact.
  import * as api from '$lib/api';
  import { currentRoute, location, navigate, startRouter } from '$lib/router.svelte.js';
  import { initTheme } from '$lib/theme.svelte.js';
  import { initShortcuts, onShortcut } from '$lib/shortcuts.svelte.js';
  import { bootstrap, isAdmin, isOnboardDismissed, session, shouldOnboard } from '$lib/session.svelte.js';
  import { brandName, loadBrand } from '$lib/brand.svelte.js';
  import { push as pushToast } from '$lib/toast.svelte.js';
  import { load as loadModelPrefs } from '$lib/chat/model-prefs.svelte.js';
  import { refreshCapabilities } from '$lib/chat/state.svelte.js';
  import { bootAccent } from '$lib/accent-sync.svelte.js';
  import Toasts from '$lib/extra/ToastHost.svelte';
  import CommandPalette from '$lib/extra/CommandPalette.svelte';

  import Sidebar from '$lib/ui/Sidebar.svelte';
  import ConfirmDialog from '$lib/ui/ConfirmDialog.svelte';
  import IconButton from '$lib/ui/IconButton.svelte';

  import Home from './routes/Home.svelte';
  import ChatView from './routes/ChatView.svelte';
  import Compare from './routes/Compare.svelte';
  import Gallery from './routes/Gallery.svelte';
  import Knowledge from './routes/Knowledge.svelte';
  import Images from './routes/Images.svelte';
  import Settings from './routes/Settings.svelte';
  import Admin from './routes/Admin.svelte';
  import Login from './routes/Login.svelte';
  import Register from './routes/Register.svelte';
  import FirstRun from './routes/FirstRun.svelte';
  import Onboarding from './routes/Onboarding.svelte';
  import Share from './routes/Share.svelte';
  import Notes from './routes/Notes.svelte';
  import NoteShare from './routes/NoteShare.svelte';
  import AboutModal from './lib/ui/AboutModal.svelte';
  import VoiceCall from '$lib/chat/VoiceCall.svelte';
  import InstallBanner from '$lib/ui/InstallBanner.svelte';

  import { CloudOff, Compass, Menu, Plus, X } from 'lucide-svelte';

  const route = $derived(currentRoute());
  // auth + public pages render bare (no app chrome)
  const bare = $derived(['login', 'register', 'welcome', 'onboarding', 'share', 'note'].includes(route.name));

  // ----- online/offline (chrome only; bare pages never show it) -----
  let online = $state(navigator.onLine);
  $effect(() => {
    const on = () => {
      online = true;
      window.dispatchEvent(new CustomEvent('chatgo:online-state', { detail: { online: true } }));
      pushToast('Back online', 'success', 2000);
    };
    const off = () => {
      online = false;
      window.dispatchEvent(new CustomEvent('chatgo:online-state', { detail: { online: false } }));
    };
    window.addEventListener('online', on);
    window.addEventListener('offline', off);
    return () => {
      window.removeEventListener('online', on);
      window.removeEventListener('offline', off);
    };
  });

  // ----- sidebar state -----
  const COLLAPSE_KEY = 'chatgo:sidebar-collapsed';
  let collapsed = $state(
    (() => {
      try {
        return localStorage.getItem(COLLAPSE_KEY) === '1';
      } catch {
        return false;
      }
    })(),
  );
  function toggleCollapse() {
    collapsed = !collapsed;
    try {
      localStorage.setItem(COLLAPSE_KEY, collapsed ? '1' : '0');
    } catch {
      /* ignore */
    }
  }

  let isMobile = $state(
    typeof window !== 'undefined' ? window.matchMedia('(max-width: 767px)').matches : false,
  );
  let mobileOpen = $state(false);
  const rail = $derived(collapsed && !isMobile);

  // ----- top-bar title (chat route) -----
  let chatTitle = $state('');

  $effect(() => {
    const mq = window.matchMedia('(max-width: 767px)');
    const on = (e: MediaQueryListEvent) => {
      isMobile = e.matches;
      if (!e.matches) mobileOpen = false;
    };
    mq.addEventListener('change', on);
    return () => mq.removeEventListener('change', on);
  });

  $effect(() => {
    initTheme();
    initShortcuts();
    void bootstrap();
    loadBrand(); // public endpoint — safe pre-login; brand rows read it live
    return startRouter();
  });

  // close the drawer on navigation
  $effect(() => {
    void location.path;
    mobileOpen = false;
  });

  // Server-synced model prefs (default + hidden) — one fetch shared via the
  // model-prefs module; Home/ModelPicker/CommandPalette/Settings read it live.
  // Re-runs on login/logout; the module re-fetches after a failure.
  $effect(() => {
    if (!session.ready || !session.user) return;
    void loadModelPrefs();
  });

  // Server-synced accent (docs/FEATURES-V2.md): pulls the me-settings "accent"
  // key so the choice follows the account, and pushes a pre-existing local
  // choice up once. Separate module call rather than reusing the onboarding
  // getMeSettings below — that one only runs for admins on /home.
  $effect(() => {
    if (!session.ready || !session.user) return;
    void bootAccent();
  });

  // Probe the web-search capability once auth is known so BOTH the Home
  // composer and ChatView's composer can show the Search pill without waiting
  // for a chat route to mount. Idempotent per app start (cached + capProbed).
  $effect(() => {
    if (!session.ready || !session.user) return;
    void refreshCapabilities(session.user?.role);
  });

  // fresh-admin wizard nudge (AUTHGATE-CONTRACT §3): an admin on home whose
  // setup wizard is unfinished gets routed to /onboarding. The navigate()
  // below flips route.name, so this effect early-returns on re-run — no loop.
  // isOnboardDismissed() is the second lock: once the wizard finishes (even
  // if saving setup_done failed), never bounce the user back into it.
  $effect(() => {
    if (!session.ready || !isAdmin() || isOnboardDismissed() || route.name !== 'home') return;
    void api
      .getMeSettings()
      .then((s) => {
        // still on home when the response lands (avoid racing user navigation)
        if (route.name !== 'home') return;
        if (shouldOnboard(session.user, s, { first_run: session.firstRun })) {
          navigate('/onboarding', { replace: true });
        }
      })
      .catch(() => {
        /* settings unavailable — stay on home */
      });
  });

  // chat title for the mobile bar + document title
  $effect(() => {
    if (route.name !== 'chat') {
      chatTitle = '';
      return;
    }
    const id = route.params.id;
    let cancelled = false;
    chatTitle = 'Chat';
    void api
      .getChat(id)
      .then((c) => {
        if (cancelled) return;
        chatTitle = c.title || 'Chat';
      })
      .catch(() => {
        if (!cancelled) chatTitle = 'Chat';
      });
    return () => {
      cancelled = true;
    };
  });

  // Tab title: brand follows the admin-set instance name (see lib/brand).
  $effect(() => {
    document.title = route.name === 'chat' && chatTitle ? `${chatTitle} · ${brandName()}` : brandName();
  });

  // Live re-title while streaming: ChatView's SSE `title` handler broadcasts
  // chatgo:title once the server generates the chat's auto-title. Without
  // this the mobile bar keeps the placeholder fetched at route change until
  // the next navigation (the sidebar refreshes itself via location.path).
  $effect(() => {
    const onTitle = (e: Event) => {
      const d = (e as CustomEvent<{ chat_id?: string; title?: string }>).detail;
      if (d?.title && route.name === 'chat' && d.chat_id === route.params.id) {
        chatTitle = d.title;
      }
    };
    window.addEventListener('chatgo:title', onTitle);
    return () => window.removeEventListener('chatgo:title', onTitle);
  });

  // ----- voice call (OWUI parity): any surface may raise 'chatgo:voice-call'
  // (Composer button, ⌘K action); the overlay lives at the shell so the call
  // survives navigation until the user hangs up. -----
  let voiceOpen = $state(false);
  $effect(() => {
    const on = () => (voiceOpen = true);
    window.addEventListener('chatgo:voice-call', on);
    return () => window.removeEventListener('chatgo:voice-call', on);
  });

  // ⌘B — collapse sidebar (desktop) / toggle drawer (mobile); Esc closes drawer.
  // ⌘N — new chat (OWUI parity); Alt+←/→ — SPA back/forward.
  $effect(() => {
    const offB = onShortcut('mod+b', () => {
      if (bare) return;
      if (isMobile) mobileOpen = !mobileOpen;
      else toggleCollapse();
    });
    const offN = onShortcut('mod+n', () => {
      if (bare) return;
      mobileOpen = false;
      navigate('/');
    });
    const offBack = onShortcut('alt+arrowleft', () => window.history.back());
    const offFwd = onShortcut('alt+arrowright', () => window.history.forward());
    const offEsc = onShortcut('escape', () => {
      if (mobileOpen) mobileOpen = false;
    });
    return () => {
      offB();
      offN();
      offBack();
      offFwd();
      offEsc();
    };
  });

  // SPA-ify same-origin anchor clicks (router is pushState-based)
  $effect(() => {
    const onClick = (e: MouseEvent) => {
      if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
      const a = (e.target as Element | null)?.closest?.('a');
      if (!a) return;
      const href = a.getAttribute('href');
      if (!href || !href.startsWith('/') || a.target || a.hasAttribute('download') || a.hasAttribute('data-no-spa')) return;
      e.preventDefault();
      navigate(href);
    };
    window.addEventListener('click', onClick);
    return () => window.removeEventListener('click', onClick);
  });
</script>

{#if bare}
  {#if route.name === 'login'}
    <Login />
  {:else if route.name === 'register'}
    <Register />
  {:else if route.name === 'welcome'}
    <FirstRun />
  {:else if route.name === 'onboarding'}
    <Onboarding />
  {:else if route.name === 'note'}
    <NoteShare token={route.params.token} />
  {:else}
    <Share token={route.params.token} />
  {/if}
{:else}
  <!-- Route-change tick: pushState nav is instant, so this is a ≤400ms
       confirmation streak (not a fake loader); re-keyed per full path. -->
  {#key route.path}
    <div class="route-bar" aria-hidden="true"></div>
  {/key}
  {#if !online}
    <div class="offline-bar" role="status">
      <CloudOff size={13} />
      <span>Offline — changes will wait until you're back</span>
    </div>
  {/if}
  <div class="flex h-full overflow-hidden">
    <Sidebar
      {rail}
      {mobileOpen}
      onToggleCollapse={toggleCollapse}
      onCloseMobile={() => (mobileOpen = false)}
    />

    <!-- backdrop for the off-canvas drawer -->
    {#if mobileOpen}
      <div
        class="fixed inset-0 z-30 bg-black/50 backdrop-blur-[1px] md:hidden"
        role="presentation"
        aria-hidden="true"
        onclick={() => (mobileOpen = false)}
      ></div>
    {/if}

    <div class="flex min-w-0 flex-1 flex-col">
      <!-- mobile top bar — quiet #171717 bar, fill contrast only (§3) -->
      <header
        class="flex h-12 shrink-0 items-center gap-1 px-2 md:hidden"
        style="background:var(--bg-deep); padding-top:env(safe-area-inset-top)"
      >
        <IconButton label="Open sidebar" onclick={() => (mobileOpen = true)}>
          <Menu class="size-5" />
        </IconButton>
        <h1 class="min-w-0 flex-1 truncate px-1 text-[15px] font-medium">{chatTitle || brandName()}</h1>
        <IconButton label="New chat" onclick={() => navigate('/')}>
          <Plus class="size-5" />
        </IconButton>
      </header>

      <!-- main scroll container — keyed by route so the entrance animation
           replays per navigation (pages already remount per {#if} branch) -->
      <main class="min-h-0 flex-1 overflow-y-auto">
        {#key route.name}
        <div class="view-in">
        {#if route.name === 'home'}
          <Home />
        {:else if route.name === 'chat'}
          <ChatView id={route.params.id} />
        {:else if route.name === 'compare'}
          <Compare />
        {:else if route.name === 'gallery'}
          <Gallery />
        {:else if route.name === 'knowledge'}
          <Knowledge />
        {:else if route.name === 'images'}
          <Images />
        {:else if route.name === 'notes'}
          <Notes />
        {:else if route.name === 'settings'}
          <Settings />
        {:else if route.name === 'admin'}
          <Admin />
        {:else}
          <!-- 404: friendly card (P2-5) — chrome stays, actions adapt to the
               session; anonymous hits are also bounced to /login by the
               session gate, this is the pre-redirect/edge surface. -->
          <div class="flex h-full items-center justify-center p-6">
            <div class="w-full max-w-sm rounded-2xl p-6 text-center" style="background:var(--panel); border:1px solid var(--border)">
              <div class="mx-auto mb-3 grid size-10 place-items-center rounded-xl" style="background:var(--fill-hover); color:var(--muted)">
                <Compass class="size-5" />
              </div>
              <h2 class="text-[15px] font-semibold tracking-tight">Page not found</h2>
              <p class="mt-1 mb-4 text-sm" style="color:var(--muted)">
                We couldn't find <code class="rounded px-1" style="background:var(--fill-hover)">{location.path}</code> on
                {brandName()}.
              </p>
              <div class="flex items-center justify-center gap-2">
                <button
                  class="h-9 rounded-lg px-3.5 text-sm font-medium transition-opacity hover:opacity-90"
                  style="background:var(--accent); color:var(--accent-fg)"
                  onclick={() => navigate('/')}
                >{session.authenticated ? 'Go home' : `Sign in to ${brandName()}`}</button
                >
                {#if !session.authenticated}
                  <a
                    href="/"
                    class="h-9 inline-grid place-items-center rounded-lg px-3.5 text-sm"
                    style="border:1px solid var(--border); color:var(--muted)"
                    onclick={(e) => {
                      e.preventDefault();
                      navigate('/');
                    }}
                  >Back to start</a
                  >
                {/if}
              </div>
            </div>
          </div>
        {/if}
        </div>
        {/key}
      </main>
    </div>
  </div>
{/if}

<ConfirmDialog />

{#if voiceOpen}
  <VoiceCall onclose={() => (voiceOpen = false)} />
{/if}

{#if session.user}
  <InstallBanner />
{/if}

<!-- themed toast stack + global ⌘K palette (FE-extra components, mounted here) -->
<Toasts />
<CommandPalette />
<AboutModal />

<style>
  /* Route-change tick: quick 8%→80% streak then fade; total ≤ 400ms.
     Pure CSS — remounting via {#key route.path} restarts the animation. */
  .route-bar {
    position: fixed;
    top: 0;
    left: 0;
    height: 2px;
    z-index: 60;
    pointer-events: none;
    background: linear-gradient(90deg, color-mix(in srgb, var(--acc) 55%, transparent), var(--acc));
    animation: route-run 380ms ease-out forwards;
  }
  @keyframes route-run {
    0% {
      width: 8%;
      opacity: 1;
    }
    60% {
      width: 80%;
      opacity: 1;
    }
    100% {
      width: 82%;
      opacity: 0;
    }
  }
  /* Reduced motion: opacity pulse only, no width travel (beats the global
     0.01ms kill-switch via !important so the confirmation still reads). */
  @media (prefers-reduced-motion: reduce) {
    .route-bar {
      width: 100%;
      animation: route-pulse 300ms ease-out forwards !important;
    }
    @keyframes route-pulse {
      0% {
        opacity: 0;
      }
      30% {
        opacity: 1;
      }
      100% {
        opacity: 0;
      }
    }
  }

  /* Offline strip — slim, full-bleed, amber-tinted; sits under the route
     tick and above all content. Non-interactive (pointer-events none) so it
     never blocks the UI while conditions are bad. */
  .offline-bar {
    position: fixed;
    top: 2px; /* clear the route tick */
    left: 0;
    right: 0;
    z-index: 55;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    padding: 4px 12px;
    font-size: 12px;
    color: var(--text);
    background: color-mix(in srgb, #f59e0b 12%, var(--panel));
    border-bottom: 1px solid color-mix(in srgb, #f59e0b 35%, var(--border));
    pointer-events: none;
  }
</style>
