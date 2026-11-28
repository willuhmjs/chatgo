<script lang="ts">
  // Minimal modal primitive (local to FE-chat; see IconButton note).
  // Polish round §7: darker full-bleed backdrop, quiet chrome, 150ms fade.
  import type { Snippet } from 'svelte';
  import { tick } from 'svelte';
  import X from 'lucide-svelte/icons/x';

  let {
    open,
    onclose,
    children,
    labelledby = 'modal-title',
  }: {
    open: boolean;
    onclose: () => void;
    children: Snippet;
    labelledby?: string;
  } = $props();

  const FOCUSABLE =
    'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])';

  // Latest onclose kept in a plain (untracked) let so the focus effect below
  // re-runs only on open/close transitions, never on parent re-renders.
  let closeFn = onclose;
  $effect(() => {
    closeFn = onclose;
  });

  // bind:this target is a plain let on purpose: reading it inside the $effect
  // must NOT create a dependency (re-running would restore focus mid-session).
  let dialogEl: HTMLDivElement | null = null;

  $effect(() => {
    if (!open) return;
    const prev = document.activeElement as HTMLElement | null;
    void tick().then(() => {
      if (!dialogEl) return;
      const target =
        dialogEl.querySelector<HTMLElement>('[autofocus]') ?? dialogEl.querySelector<HTMLElement>(FOCUSABLE);
      (target ?? dialogEl)?.focus();
    });
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        closeFn();
      } else if (e.key === 'Tab' && dialogEl) {
        const els = [...dialogEl.querySelectorAll<HTMLElement>(FOCUSABLE)].filter(
          (el) => el.offsetParent !== null || el === document.activeElement,
        );
        if (!els.length) {
          e.preventDefault();
          return;
        }
        const first = els[0];
        const last = els[els.length - 1];
        const active = document.activeElement;
        if (e.shiftKey && (active === first || !dialogEl.contains(active))) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && (active === last || !dialogEl.contains(active))) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener('keydown', onKey, true);
    return () => {
      document.removeEventListener('keydown', onKey, true);
      prev?.focus?.();
    };
  });
</script>

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_noninteractive_element_interactions -->
  <div
    class="scrim fixed inset-0 z-50 flex items-center justify-center p-4"
    role="presentation"
    onclick={(e) => {
      if (e.target === e.currentTarget) onclose();
    }}
  >
    <div
      class="pop relative max-h-full w-full max-w-fit outline-none"
      role="dialog"
      aria-modal="true"
      aria-labelledby={labelledby}
      tabindex="-1"
      bind:this={dialogEl}
    >
      <button
        type="button"
        class="close"
        title="Close (Esc)"
        aria-label="Close"
        onclick={onclose}
      >
        <X size={18} />
      </button>
      {@render children()}
    </div>
  </div>
{/if}

<style>
  .scrim {
    background: rgb(0 0 0 / 0.85);
    animation: modal-fade 150ms ease-out;
  }
  .pop {
    animation: modal-pop 150ms ease-out;
  }
  .close {
    position: absolute;
    top: -2.5rem;
    right: 0;
    display: inline-flex;
    padding: 0.35rem;
    border: 0;
    border-radius: 999px;
    background: transparent;
    color: var(--muted, #a8a8a8);
    cursor: pointer;
    transition:
      color 120ms ease,
      background 120ms ease;
  }
  .close:hover {
    color: var(--text);
    background: var(--fill-hover, rgb(255 255 255 / 0.065));
  }
  @keyframes modal-fade {
    from {
      opacity: 0;
    }
    to {
      opacity: 1;
    }
  }
  @keyframes modal-pop {
    from {
      opacity: 0;
      transform: scale(0.98);
    }
    to {
      opacity: 1;
      transform: none;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .scrim,
    .pop {
      animation: none;
    }
  }
</style>
