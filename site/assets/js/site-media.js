// Controls every managed video clip of the site: the scenes of the home page
// and the standalone clips of the video-clip shortcode. A clip plays only when
// it belongs to the active theme, is on screen, and the visitor did not ask
// for reduced motion. No markup sets `autoplay`, so this script is the one
// place that starts a clip.
//
// layouts/_partials/custom/head-end.html bundles this script with js.Build,
// which resolves the import below.
import { chooseClipSource } from './lib/clip-source.mjs';

(function () {
  if (window.__lmSiteMediaWired) return;
  window.__lmSiteMediaWired = true;

  const mq = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null;
  const pauseTimers = new WeakMap();
  const inViewport = new WeakMap();
  const sceneControllers = new WeakMap();
  const FADE_FALLBACK_MS = 380;
  const AUTO_ADVANCE_DELAY_MS = 2500;
  const SWIPE_MIN_X = 40;
  const SWIPE_RATIO = 1.2;
  const SCENES = '.lm-scenes';
  const SCENE_PANEL = '.lm-scene-panel';
  const SCENE_STAGE = '.lm-scene-stage';

  function isDarkTheme() {
    return document.documentElement.classList.contains('dark');
  }

  function isReducedMotion() {
    return Boolean(mq && mq.matches);
  }

  // A scene that the page does not show yet holds its poster sources in data
  // attributes (see _partials/doc-image.html), so that the first view fetches
  // the poster of the first scene only.
  function hydratePosters(root) {
    root.querySelectorAll('img[data-lm-poster-set]').forEach((img) => {
      img.srcset = img.dataset.lmPosterSet;
      img.src = img.dataset.lmPoster;
      delete img.dataset.lmPosterSet;
      delete img.dataset.lmPoster;
    });
  }

  // Each clip has two sizes (see lib/clip-source.mjs for the choice). The
  // `width` of the <video> is half the width of its 2x poster, which is the
  // width of the small clip (see _partials/theme-video.html).
  function videoSource(video) {
    return chooseClipSource({
      small: video.dataset.videoSrc,
      large: video.dataset.videoSrc2x,
      smallWidth: video.getAttribute('width'),
      cssWidth: video.clientWidth,
      devicePixelRatio: window.devicePixelRatio,
    });
  }

  function hydrateVideo(video) {
    if (!video.dataset.srcLoaded && video.dataset.videoSrc) {
      video.dataset.srcLoaded = 'true';
      // The clip covers its poster image once it shows its own frames.
      video.addEventListener('playing', () => video.classList.add('is-visible'));
      const source = document.createElement('source');
      source.src = videoSource(video);
      source.type = 'video/mp4';
      video.appendChild(source);
      video.load();
    }
  }

  // Under reduced motion no clip starts by itself, and a browser can refuse to
  // start one. The visitor then needs the native controls, so the clip must
  // show: it takes the poster image as its own poster and covers that image.
  function showControls(video) {
    const poster = video.parentElement && video.parentElement.querySelector('.lm-clip-poster');
    if (poster && !video.getAttribute('poster')) {
      video.setAttribute('poster', poster.currentSrc || poster.src);
    }
    video.controls = true;
    video.classList.add('is-visible');
  }

  function clearPauseTimer(video) {
    const timer = pauseTimers.get(video);
    if (timer) {
      clearTimeout(timer);
      pauseTimers.delete(video);
    }
  }

  function syncVideo(video, visible, restart, options) {
    const matchesTheme = (video.dataset.themeVariant === 'dark') === isDarkTheme();
    const reduced = isReducedMotion();
    const pageVisible = !document.hidden;
    const autoCycle = Boolean(options && options.autoCycle && !reduced);
    clearPauseTimer(video);

    if (video.dataset.videoRole === 'scene') {
      video.loop = !autoCycle;
    }

    if (visible && pageVisible && matchesTheme) {
      hydrateVideo(video);
      if (reduced) {
        showControls(video);
        video.pause();
        return;
      }
      video.controls = false;
      if (restart && video.readyState >= 1) {
        try {
          video.currentTime = 0;
        } catch {
          // Ignore seek errors before metadata is ready.
        }
      }
      video.play().catch((error) => {
        // Safari with "Never Auto-Play", Firefox with "Block Audio and Video",
        // and iOS in Low Power Mode refuse to start a clip by itself. A pause
        // that interrupts the start rejects with AbortError and needs nothing.
        if (error && error.name === 'NotAllowedError') {
          showControls(video);
          if (options && options.onAutoplayBlocked) options.onAutoplayBlocked();
        }
      });
      return;
    }

    if (!video.paused) {
      const panel = video.closest(SCENE_PANEL);
      if (panel && !reduced && matchesTheme && pageVisible) {
        // Keep the clip of the outgoing scene moving during its CSS opacity crossfade.
        const finishPause = () => {
          clearPauseTimer(video);
          panel.removeEventListener('transitionend', onEnd);
          if (!panel.classList.contains('is-active') || (video.dataset.themeVariant === 'dark') !== isDarkTheme()) {
            video.pause();
          }
        };
        const onEnd = (event) => {
          if (event.target === panel && event.propertyName === 'opacity') finishPause();
        };
        panel.addEventListener('transitionend', onEnd);
        pauseTimers.set(video, setTimeout(finishPause, FADE_FALLBACK_MS));
      } else {
        video.pause();
      }
    }
  }

  function initAll() {
    const sceneRoots = Array.from(document.querySelectorAll(SCENES));
    const standaloneClips = Array.from(
      document.querySelectorAll('video.lm-managed-video[data-video-role="clip"]')
    );

    const syncScenes = (root, restartActive) => {
      const rootVisible = inViewport.get(root) !== false;
      const controller = sceneControllers.get(root);
      const autoCycle = Boolean(controller && controller.isAutoCycling());
      const onAutoplayBlocked = controller ? controller.stopAutoCycle : null;
      if (controller) controller.onVisibilitySync(rootVisible && !document.hidden);
      root.querySelectorAll(SCENE_PANEL).forEach((panel) => {
        const panelActive = panel.classList.contains('is-active');
        panel.querySelectorAll('video.lm-managed-video').forEach((video) => {
          syncVideo(video, rootVisible && panelActive, restartActive && panelActive, {
            autoCycle,
            onAutoplayBlocked,
          });
        });
      });
    };

    const syncAll = () => {
      sceneRoots.forEach((root) => syncScenes(root, false));
      standaloneClips.forEach((video) => {
        const figure = video.closest('figure') || video;
        syncVideo(video, inViewport.get(figure) === true, false);
      });
    };

    sceneRoots.forEach((root) => {
      if (root.dataset.wired === 'true') return;
      root.dataset.wired = 'true';
      inViewport.set(root, true);

      const tabs = Array.from(root.querySelectorAll('[role="tab"]'));
      const panels = Array.from(root.querySelectorAll('[role="tabpanel"]'));
      const stage = root.querySelector(SCENE_STAGE) || root;

      let autoCycle = tabs.length > 1;
      let hovered = false;
      let focused = false;
      let advanceTimer = null;
      let pendingAdvance = false;

      const clearAdvanceTimer = () => {
        if (advanceTimer !== null) {
          clearTimeout(advanceTimer);
          advanceTimer = null;
        }
      };

      const activeIndex = () => {
        const idx = tabs.findIndex((tab) => tab.getAttribute('aria-selected') === 'true');
        return idx >= 0 ? idx : 0;
      };

      const canAutoCycle = () =>
        autoCycle && tabs.length > 1 && !isReducedMotion() && !document.hidden && inViewport.get(root) !== false;

      const stopAutoCycle = () => {
        autoCycle = false;
        pendingAdvance = false;
        clearAdvanceTimer();
        root.querySelectorAll('video.lm-managed-video[data-video-role="scene"]').forEach((video) => {
          video.loop = true;
        });
      };

      const activate = (nextTab, focusTab, manual) => {
        if (manual) stopAutoCycle();
        else {
          clearAdvanceTimer();
          pendingAdvance = false;
        }
        const targetId = nextTab.getAttribute('aria-controls');
        tabs.forEach((tab) => {
          const active = tab === nextTab;
          tab.setAttribute('aria-selected', active ? 'true' : 'false');
          tab.tabIndex = active ? 0 : -1;
        });
        panels.forEach((panel) => {
          const active = panel.id === targetId;
          panel.classList.toggle('is-active', active);
          if (active) {
            hydratePosters(panel);
            panel.removeAttribute('aria-hidden');
            panel.removeAttribute('inert');
          } else {
            panel.setAttribute('aria-hidden', 'true');
            panel.setAttribute('inert', '');
          }
        });
        if (focusTab) nextTab.focus();
        syncScenes(root, true);
      };

      const scheduleAdvance = () => {
        clearAdvanceTimer();
        if (!autoCycle || tabs.length <= 1 || isReducedMotion()) {
          pendingAdvance = false;
          return;
        }
        if (hovered || focused || document.hidden || inViewport.get(root) === false) {
          pendingAdvance = true;
          return;
        }
        pendingAdvance = false;
        advanceTimer = setTimeout(() => {
          advanceTimer = null;
          if (!canAutoCycle() || hovered || focused) {
            pendingAdvance = autoCycle && !isReducedMotion();
            return;
          }
          const next = (activeIndex() + 1) % tabs.length;
          activate(tabs[next], false, false);
        }, AUTO_ADVANCE_DELAY_MS);
      };

      sceneControllers.set(root, {
        isAutoCycling: () => autoCycle && tabs.length > 1 && !isReducedMotion(),
        stopAutoCycle,
        onVisibilitySync: (visible) => {
          if (isReducedMotion()) {
            clearAdvanceTimer();
            pendingAdvance = false;
            return;
          }
          if (!visible) {
            if (advanceTimer !== null) {
              clearAdvanceTimer();
              pendingAdvance = true;
            }
          } else if (pendingAdvance && !hovered && !focused) {
            scheduleAdvance();
          }
        },
      });

      // Advance calmly after the active scene's clip completes once.
      root.querySelectorAll('video.lm-managed-video[data-video-role="scene"]').forEach((video) => {
        video.addEventListener('ended', () => {
          if (!autoCycle || video.controls || isReducedMotion()) return;
          const panel = video.closest(SCENE_PANEL);
          if (!panel || !panel.classList.contains('is-active')) return;
          if ((video.dataset.themeVariant === 'dark') !== isDarkTheme()) return;
          scheduleAdvance();
        });
      });

      // Pause pending tab switches while the visitor hovers or focuses the scenes.
      root.addEventListener('pointerenter', () => {
        hovered = true;
        if (advanceTimer !== null) {
          clearAdvanceTimer();
          pendingAdvance = true;
        }
      });
      root.addEventListener('pointerleave', () => {
        hovered = false;
        if (pendingAdvance) scheduleAdvance();
      });
      root.addEventListener('focusin', () => {
        focused = true;
        if (advanceTimer !== null) {
          clearAdvanceTimer();
          pendingAdvance = true;
        }
      });
      root.addEventListener('focusout', (event) => {
        if (event.relatedTarget && root.contains(event.relatedTarget)) return;
        focused = false;
        if (pendingAdvance) scheduleAdvance();
      });

      tabs.forEach((tab, index) => {
        tab.addEventListener('click', () => activate(tab, false, true));
        tab.addEventListener('keydown', (event) => {
          let nextIndex = null;
          if (event.key === 'ArrowRight') nextIndex = (index + 1) % tabs.length;
          else if (event.key === 'ArrowLeft') nextIndex = (index - 1 + tabs.length) % tabs.length;
          else if (event.key === 'Home') nextIndex = 0;
          else if (event.key === 'End') nextIndex = tabs.length - 1;
          if (nextIndex === null) return;
          event.preventDefault();
          activate(tabs[nextIndex], true, true);
        });
      });

      // Horizontal touch swipe on the scene stage switches tabs while keeping
      // vertical scrolling and multi-touch pinch-zoom untouched.
      if (tabs.length > 1) {
        let swipe = null;
        stage.addEventListener(
          'touchstart',
          (event) => {
            if (!event.touches || event.touches.length !== 1) {
              swipe = null;
              return;
            }
            const targetVideo = event.target && event.target.closest && event.target.closest('video');
            if (targetVideo && targetVideo.controls) {
              swipe = null;
              return;
            }
            const touch = event.touches[0];
            swipe = { x: touch.clientX, y: touch.clientY, cancelled: false };
          },
          { passive: true }
        );
        stage.addEventListener(
          'touchmove',
          (event) => {
            if (!swipe) return;
            if (!event.touches || event.touches.length > 1) swipe.cancelled = true;
          },
          { passive: true }
        );
        stage.addEventListener('touchcancel', () => {
          swipe = null;
        });
        stage.addEventListener(
          'touchend',
          (event) => {
            if (!swipe) return;
            const start = swipe;
            swipe = null;
            if (start.cancelled || !event.changedTouches || event.changedTouches.length === 0) return;
            const touch = event.changedTouches[0];
            const dx = touch.clientX - start.x;
            const dy = touch.clientY - start.y;
            if (Math.abs(dx) < SWIPE_MIN_X || Math.abs(dx) <= Math.abs(dy) * SWIPE_RATIO) return;
            const delta = dx < 0 ? 1 : -1;
            const nextIndex = (activeIndex() + delta + tabs.length) % tabs.length;
            activate(tabs[nextIndex], false, true);
          },
          { passive: true }
        );
      }
    });

    if (typeof IntersectionObserver !== 'undefined') {
      const observer = new IntersectionObserver(
        (entries) => {
          entries.forEach((entry) => {
            inViewport.set(entry.target, entry.isIntersecting);
            if (entry.target.matches(SCENES)) {
              syncScenes(entry.target, false);
            } else {
              entry.target.querySelectorAll('video.lm-managed-video[data-video-role="clip"]').forEach((video) => {
                syncVideo(video, entry.isIntersecting, false);
              });
            }
          });
        },
        { rootMargin: '150px 0px', threshold: 0.05 }
      );
      sceneRoots.forEach((root) => observer.observe(root));
      const clipFigures = new Set(standaloneClips.map((v) => v.closest('figure') || v));
      clipFigures.forEach((fig) => observer.observe(fig));
    } else {
      standaloneClips.forEach((v) => inViewport.set(v.closest('figure') || v, true));
    }

    if (mq) {
      if (mq.addEventListener) mq.addEventListener('change', syncAll);
      else if (mq.addListener) mq.addListener(syncAll);
    }

    document.addEventListener('visibilitychange', syncAll);

    if (typeof MutationObserver !== 'undefined') {
      let lastIsDark = isDarkTheme();
      new MutationObserver(() => {
        const nextIsDark = isDarkTheme();
        if (nextIsDark === lastIsDark) return;
        lastIsDark = nextIsDark;
        syncAll();
      }).observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['class'],
      });
    }

    syncAll();

    // Fetch the posters of the other scenes once the page finished loading,
    // so that a later switch shows its poster at once. A visitor who asks the
    // browser to save data fetches a poster only when its scene opens
    // (activate above): the other posters weigh about 0.45 MB at 2x.
    const savesData = Boolean(navigator.connection && navigator.connection.saveData);
    if (!savesData) {
      const hydrateRest = () => sceneRoots.forEach(hydratePosters);
      if (document.readyState === 'complete') hydrateRest();
      else window.addEventListener('load', hydrateRest, { once: true });
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initAll, { once: true });
  } else {
    initAll();
  }
})();
