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
  if (window.__lmSiteMediaWired)
    return
  window.__lmSiteMediaWired = true

  const mq = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null
  const pauseTimers = new WeakMap()
  const inViewport = new WeakMap()
  const sceneControllers = new WeakMap()
  const SLIDE_FALLBACK_MS = 420
  const AUTO_ADVANCE_DELAY_MS = 200
  const SWIPE_MIN_X = 40
  const SWIPE_RATIO = 1.2
  const SCENES = '.lm-scenes'
  const SCENE_TABS = '.lm-scene-tabs'
  const SCENE_PANEL = '.lm-scene-panel'
  const SCENE_STAGE = '.lm-scene-stage'
  const SCENE_NAV_PREV = '.lm-scene-nav--prev'
  const SCENE_NAV_NEXT = '.lm-scene-nav--next'
  const SLIDE_CLASSES = [
    'is-sliding',
    'is-leaving',
    'is-entering-next',
    'is-entering-prev',
    'is-leaving-to-prev',
    'is-leaving-to-next',
  ]

  function isDarkTheme() {
    return document.documentElement.classList.contains('dark')
  }

  function isReducedMotion() {
    return Boolean(mq && mq.matches)
  }

  // A scene that the page does not show yet holds its poster sources in data
  // attributes (see _partials/doc-image.html), so that the first view fetches
  // the poster of the first scene only.
  function hydratePosters(root) {
    root.querySelectorAll('img[data-lm-poster-set]').forEach((img) => {
      img.srcset = img.dataset.lmPosterSet
      img.src = img.dataset.lmPoster
      delete img.dataset.lmPosterSet
      delete img.dataset.lmPoster
    })
  }

  // Each clip has two sizes (see lib/clip-source.mjs for the choice). The
  // `width` of the <video> is half the width of its 2x poster, which is the
  // width of the small clip (see _partials/theme-video.html).
  function videoSource(video) {
    return chooseClipSource({
      small: video.dataset.videoSrc,
      large: video.getAttribute('data-video-src-2x'),
      smallWidth: video.getAttribute('width'),
      cssWidth: video.clientWidth,
      devicePixelRatio: window.devicePixelRatio,
    })
  }

  function hydrateVideo(video) {
    if (!video.dataset.srcLoaded && video.dataset.videoSrc) {
      video.dataset.srcLoaded = 'true'
      // The clip covers its poster image once it shows its own frames.
      video.addEventListener('playing', () => video.classList.add('is-visible'))
      const source = document.createElement('source')
      source.src = videoSource(video)
      source.type = 'video/mp4'
      video.appendChild(source)
      video.load()
    }
  }

  // Under reduced motion no clip starts by itself, and a browser can refuse to
  // start one. The visitor then needs the native controls, so the clip must
  // show: it takes the poster image as its own poster and covers that image.
  function showControls(video) {
    const poster = video.parentElement && video.parentElement.querySelector('.lm-clip-poster')
    if (poster && !video.getAttribute('poster')) {
      video.setAttribute('poster', poster.currentSrc || poster.src)
    }
    video.controls = true
    video.classList.add('is-visible')
  }

  function clearPauseTimer(video) {
    const timer = pauseTimers.get(video)
    if (timer) {
      clearTimeout(timer)
      pauseTimers.delete(video)
    }
  }

  function setTabProgress(tab, ratio) {
    const clamped = Math.max(0, Math.min(1, Number.isFinite(ratio) ? ratio : 0))
    tab.style.setProperty('--lm-scene-progress', clamped.toFixed(4))
  }

  // Each clip ends with a crossfade back to its first frame, so that a loop
  // restarts without a jump. The crossfade blends the last frame into the
  // first, so a scene that plays once ends where the crossfade starts. Returns
  // that time in seconds, the duration for a clip without a crossfade, or 0
  // before the metadata is ready.
  function playOnceEnd(video) {
    const duration = video.duration
    if (!(duration > 0) || !Number.isFinite(duration))
      return 0
    const tailSec = Number(video.dataset.loopTailMs) / 1000
    return tailSec > 0 && tailSec < duration ? duration - tailSec : duration
  }

  // Whether a scene that plays once has nothing left to show: it ended, or it
  // reached the crossfade.
  function finishedPlayingOnce(video) {
    const end = playOnceEnd(video)
    return video.ended || (end > 0 && video.currentTime >= end)
  }

  function syncVideo(video, visible, restart, options) {
    const matchesTheme = (video.dataset.themeVariant === 'dark') === isDarkTheme()
    const reduced = isReducedMotion()
    const pageVisible = !document.hidden
    const autoCycle = Boolean(options && options.autoCycle && !reduced)
    clearPauseTimer(video)

    if (video.dataset.videoRole === 'scene') {
      video.loop = !autoCycle
    }

    if (visible && pageVisible && matchesTheme) {
      hydrateVideo(video)
      if (reduced) {
        showControls(video)
        video.pause()
        return
      }
      if (autoCycle && !restart && video.dataset.videoRole === 'scene' && finishedPlayingOnce(video)) {
        // The scene played once and holds its last frame until the next scene opens.
        return
      }
      video.controls = false
      if (restart && video.readyState >= 1) {
        try {
          video.currentTime = 0
        }
        catch {
          // Ignore seek errors before metadata is ready.
        }
      }
      video.play().catch((error) => {
        // Safari with "Never Auto-Play", Firefox with "Block Audio and Video",
        // and iOS in Low Power Mode refuse to start a clip by itself. A pause
        // that interrupts the start rejects with AbortError and needs nothing.
        if (error && error.name === 'NotAllowedError') {
          showControls(video)
          if (options && options.onAutoplayBlocked)
            options.onAutoplayBlocked()
        }
      })
      return
    }

    if (!video.paused) {
      const panel = video.closest(SCENE_PANEL)
      if (panel && !reduced && matchesTheme && pageVisible) {
        // Keep the clip of the outgoing scene moving during its horizontal slide.
        const finishPause = () => {
          clearPauseTimer(video)
          // oxlint-disable-next-line no-use-before-define -- `onEnd` calls this function, so one of the two comes first
          panel.removeEventListener('transitionend', onEnd)
          if (!panel.classList.contains('is-active') || (video.dataset.themeVariant === 'dark') !== isDarkTheme()) {
            video.pause()
          }
        }
        const onEnd = (event) => {
          if (event.target === panel && event.propertyName === 'transform')
            finishPause()
        }
        panel.addEventListener('transitionend', onEnd)
        pauseTimers.set(video, setTimeout(finishPause, SLIDE_FALLBACK_MS))
      }
      else {
        video.pause()
      }
    }
  }

  function initAll() {
    const sceneRoots = Array.from(document.querySelectorAll(SCENES))
    const standaloneClips = Array.from(
      document.querySelectorAll('video.lm-managed-video[data-video-role="clip"]'),
    )

    const syncScenes = (root, restartActive) => {
      const rootVisible = inViewport.get(root) !== false
      const controller = sceneControllers.get(root)
      const autoCycle = Boolean(controller && controller.isAutoCycling())
      const onAutoplayBlocked = controller ? controller.stopAutoCycle : null
      if (controller)
        controller.onVisibilitySync(rootVisible && !document.hidden)
      root.querySelectorAll(SCENE_PANEL).forEach((panel) => {
        const panelActive = panel.classList.contains('is-active')
        panel.querySelectorAll('video.lm-managed-video').forEach((video) => {
          syncVideo(video, rootVisible && panelActive, restartActive && panelActive, {
            autoCycle,
            onAutoplayBlocked,
          })
        })
      })
      if (controller)
        controller.syncProgress()
    }

    const syncAll = () => {
      sceneRoots.forEach(root => syncScenes(root, false))
      standaloneClips.forEach((video) => {
        const figure = video.closest('figure') || video
        syncVideo(video, inViewport.get(figure) === true, false)
      })
    }

    sceneRoots.forEach((root) => {
      if (root.dataset.wired === 'true')
        return
      root.dataset.wired = 'true'
      inViewport.set(root, true)

      const tabs = Array.from(root.querySelectorAll('[role="tab"]'))
      const panels = Array.from(root.querySelectorAll('[role="tabpanel"]'))
      const tabList = root.querySelector(SCENE_TABS)
      const stage = root.querySelector(SCENE_STAGE) || root
      const prevBtn = root.querySelector(SCENE_NAV_PREV)
      const nextBtn = root.querySelector(SCENE_NAV_NEXT)

      let autoCycle = tabs.length > 1
      let hoveringTabs = false
      let focused = false
      let advanceTimer = null
      let pendingAdvance = false
      let slideTimer = null
      let slideCleanup = null
      let progressRaf = null

      const clearAdvanceTimer = () => {
        if (advanceTimer !== null) {
          clearTimeout(advanceTimer)
          advanceTimer = null
        }
      }

      const stopProgressRaf = () => {
        if (progressRaf !== null && typeof cancelAnimationFrame === 'function') {
          cancelAnimationFrame(progressRaf)
        }
        progressRaf = null
      }

      const finishActiveSlide = () => {
        if (slideTimer !== null) {
          clearTimeout(slideTimer)
          slideTimer = null
        }
        if (slideCleanup) {
          const cleanup = slideCleanup
          slideCleanup = null
          cleanup()
        }
        panels.forEach((panel) => {
          panel.classList.remove(...SLIDE_CLASSES)
        })
      }

      const activeIndex = () => {
        const idx = tabs.findIndex(tab => tab.getAttribute('aria-selected') === 'true')
        return idx >= 0 ? idx : 0
      }

      const activeSceneVideo = () => {
        const panel = panels[activeIndex()]
        if (!panel)
          return null
        const variant = isDarkTheme() ? 'dark' : 'light'
        return (
          panel.querySelector(`video.lm-managed-video[data-video-role="scene"][data-theme-variant="${variant}"]`)
          || panel.querySelector('video.lm-managed-video[data-video-role="scene"]')
        )
      }

      const isAutoCycling = () => autoCycle && tabs.length > 1 && !isReducedMotion()

      const syncAutoCycleAttr = () => {
        root.dataset.autoCycle = isAutoCycling() ? 'true' : 'false'
      }

      const clearAllProgress = () => {
        stopProgressRaf()
        tabs.forEach(tab => setTabProgress(tab, 0))
      }

      const tickProgress = () => {
        progressRaf = null
        if (!isAutoCycling() || document.hidden || inViewport.get(root) === false) {
          return
        }
        const idx = activeIndex()
        const activeTab = tabs[idx]
        const video = activeSceneVideo()
        if (!activeTab || !video)
          return
        if (!video.ended && finishedPlayingOnce(video)) {
          // The clip reached its crossfade. Hold its last frame for the slide.
          video.pause()
          // oxlint-disable-next-line no-use-before-define -- the timer runs after the whole module
          completeScene(video)
          return
        }
        const end = playOnceEnd(video)
        const ratio = video.ended ? 1 : end > 0 ? video.currentTime / end : 0
        setTabProgress(activeTab, ratio)
        if (!video.paused && !video.ended && typeof requestAnimationFrame === 'function') {
          progressRaf = requestAnimationFrame(tickProgress)
        }
      }

      const syncProgress = () => {
        syncAutoCycleAttr()
        if (!isAutoCycling()) {
          clearAllProgress()
          return
        }
        const idx = activeIndex()
        tabs.forEach((tab, tabIdx) => {
          if (tabIdx !== idx)
            setTabProgress(tab, 0)
        })
        stopProgressRaf()
        tickProgress()
      }

      const canAutoCycle = () =>
        isAutoCycling() && !document.hidden && inViewport.get(root) !== false

      const stopAutoCycle = () => {
        autoCycle = false
        pendingAdvance = false
        clearAdvanceTimer()
        syncAutoCycleAttr()
        clearAllProgress()
        root.querySelectorAll('video.lm-managed-video[data-video-role="scene"]').forEach((video) => {
          video.loop = true
        })
      }

      const activate = (nextTab, focusTab, manual, direction) => {
        if (manual) {
          stopAutoCycle()
        }
        else {
          clearAdvanceTimer()
          pendingAdvance = false
        }
        const prevIdx = activeIndex()
        const nextIdx = tabs.indexOf(nextTab)
        const prevPanel = panels[prevIdx] || null
        const targetId = nextTab.getAttribute('aria-controls')
        const nextPanel = panels.find(panel => panel.id === targetId) || null
        const shouldSlide = Boolean(prevPanel && nextPanel && prevPanel !== nextPanel && !isReducedMotion())
        const dir = direction === -1 || direction === 1 ? direction : nextIdx >= prevIdx ? 1 : -1

        finishActiveSlide()

        tabs.forEach((tab) => {
          const active = tab === nextTab
          tab.setAttribute('aria-selected', active ? 'true' : 'false')
          tab.tabIndex = active ? 0 : -1
          setTabProgress(tab, 0)
        })

        panels.forEach((panel) => {
          const active = panel === nextPanel
          panel.classList.toggle('is-active', active)
          if (active) {
            hydratePosters(panel)
            panel.removeAttribute('aria-hidden')
            panel.removeAttribute('inert')
          }
          else {
            panel.setAttribute('aria-hidden', 'true')
            panel.setAttribute('inert', '')
          }
        })

        if (shouldSlide) {
          prevPanel.classList.add('is-leaving')
          nextPanel.classList.add(dir > 0 ? 'is-entering-next' : 'is-entering-prev')
          // Force layout so the incoming panel starts at its off-screen offset before sliding in.
          void nextPanel.offsetWidth
          prevPanel.classList.add('is-sliding')
          nextPanel.classList.add('is-sliding')
          nextPanel.classList.remove('is-entering-next', 'is-entering-prev')
          prevPanel.classList.add(dir > 0 ? 'is-leaving-to-prev' : 'is-leaving-to-next')

          const onSlideEnd = (event) => {
            if (event.target === nextPanel && event.propertyName === 'transform') {
              finishActiveSlide()
            }
          }
          nextPanel.addEventListener('transitionend', onSlideEnd)
          slideCleanup = () => nextPanel.removeEventListener('transitionend', onSlideEnd)
          slideTimer = setTimeout(finishActiveSlide, SLIDE_FALLBACK_MS)
        }

        if (focusTab)
          nextTab.focus()
        const changed = prevPanel !== nextPanel
        syncScenes(root, changed)
      }

      const stepScene = (delta, focusTab, manual) => {
        if (tabs.length <= 1)
          return
        const nextIdx = (activeIndex() + delta + tabs.length) % tabs.length
        activate(tabs[nextIdx], focusTab, manual, delta > 0 ? 1 : -1)
      }

      const scheduleAdvance = () => {
        clearAdvanceTimer()
        if (!isAutoCycling()) {
          pendingAdvance = false
          return
        }
        if (hoveringTabs || focused || document.hidden || inViewport.get(root) === false) {
          pendingAdvance = true
          return
        }
        pendingAdvance = false
        advanceTimer = setTimeout(() => {
          advanceTimer = null
          if (!canAutoCycle() || hoveringTabs || focused) {
            pendingAdvance = isAutoCycling()
            return
          }
          stepScene(1, false, false)
        }, AUTO_ADVANCE_DELAY_MS)
      }

      // The active clip finished playing once: fill its progress and advance.
      const completeScene = (video) => {
        if (isAutoCycling()) {
          const activeTab = tabs[activeIndex()]
          if (activeTab)
            setTabProgress(activeTab, 1)
        }
        if (!autoCycle || video.controls || isReducedMotion())
          return
        scheduleAdvance()
      }

      sceneControllers.set(root, {
        isAutoCycling,
        stopAutoCycle,
        syncProgress,
        onVisibilitySync: (visible) => {
          syncAutoCycleAttr()
          if (isReducedMotion()) {
            clearAdvanceTimer()
            pendingAdvance = false
            clearAllProgress()
            return
          }
          if (!visible) {
            stopProgressRaf()
            if (advanceTimer !== null) {
              clearAdvanceTimer()
              pendingAdvance = true
            }
          }
          else if (pendingAdvance && !hoveringTabs && !focused) {
            scheduleAdvance()
          }
        },
      })

      // Track active scene playback progress and advance when the active clip completes once.
      root.querySelectorAll('video.lm-managed-video[data-video-role="scene"]').forEach((video) => {
        const isCurrentActiveVideo = () => {
          const panel = video.closest(SCENE_PANEL)
          return Boolean(panel && panel.classList.contains('is-active') && (video.dataset.themeVariant === 'dark') === isDarkTheme())
        }
        const updateIfActive = () => {
          if (isCurrentActiveVideo())
            syncProgress()
        }
        video.addEventListener('loadedmetadata', updateIfActive)
        video.addEventListener('playing', updateIfActive)
        video.addEventListener('timeupdate', updateIfActive)
        video.addEventListener('pause', () => {
          if (isCurrentActiveVideo())
            stopProgressRaf()
        })
        video.addEventListener('emptied', updateIfActive)
        video.addEventListener('ended', () => {
          if (!isCurrentActiveVideo())
            return
          completeScene(video)
        })
      })

      // Clicking a scene video stops auto-cycling and keeps looping that scene.
      stage.addEventListener('click', (event) => {
        const inClip = event.target && event.target.closest && event.target.closest('.lm-clip')
        if (!inClip || !autoCycle)
          return
        stopAutoCycle()
        const video = activeSceneVideo()
        if (video && video.paused && finishedPlayingOnce(video) && !isReducedMotion()) {
          try {
            video.currentTime = 0
          }
          catch {
            // Ignore seek errors before metadata is ready.
          }
          video.play().catch(() => {})
        }
      })

      // Pause pending tab switches while the visitor hovers the tab bar or focuses inside scenes.
      // Hovering the flanking prev/next buttons keeps auto-advance running.
      if (tabList) {
        tabList.addEventListener('pointerenter', () => {
          hoveringTabs = true
          if (advanceTimer !== null) {
            clearAdvanceTimer()
            pendingAdvance = true
          }
        })
        tabList.addEventListener('pointerleave', () => {
          hoveringTabs = false
          if (pendingAdvance)
            scheduleAdvance()
        })
      }

      root.addEventListener('focusin', () => {
        focused = true
        if (advanceTimer !== null) {
          clearAdvanceTimer()
          pendingAdvance = true
        }
      })
      root.addEventListener('focusout', (event) => {
        if (event.relatedTarget && root.contains(event.relatedTarget))
          return
        focused = false
        if (pendingAdvance)
          scheduleAdvance()
      })

      if (prevBtn) {
        prevBtn.addEventListener('click', () => stepScene(-1, false, true))
      }
      if (nextBtn) {
        nextBtn.addEventListener('click', () => stepScene(1, false, true))
      }

      tabs.forEach((tab, index) => {
        tab.addEventListener('click', () => activate(tab, false, true))
        tab.addEventListener('keydown', (event) => {
          let nextIndex = null
          let dir
          if (event.key === 'ArrowRight') {
            nextIndex = (index + 1) % tabs.length
            dir = 1
          }
          else if (event.key === 'ArrowLeft') {
            nextIndex = (index - 1 + tabs.length) % tabs.length
            dir = -1
          }
          else if (event.key === 'Home') {
            nextIndex = 0
            dir = -1
          }
          else if (event.key === 'End') {
            nextIndex = tabs.length - 1
            dir = 1
          }
          if (nextIndex === null)
            return
          event.preventDefault()
          activate(tabs[nextIndex], true, true, dir)
        })
      })

      // Horizontal touch swipe on the scene stage slides between tabs while keeping
      // vertical scrolling and multi-touch pinch-zoom untouched.
      if (tabs.length > 1) {
        let swipe = null
        stage.addEventListener(
          'touchstart',
          (event) => {
            if (!event.touches || event.touches.length !== 1) {
              swipe = null
              return
            }
            const targetVideo = event.target && event.target.closest && event.target.closest('video')
            if (targetVideo && targetVideo.controls) {
              swipe = null
              return
            }
            const touch = event.touches[0]
            swipe = { x: touch.clientX, y: touch.clientY, cancelled: false }
          },
          { passive: true },
        )
        stage.addEventListener(
          'touchmove',
          (event) => {
            if (!swipe)
              return
            if (!event.touches || event.touches.length > 1)
              swipe.cancelled = true
          },
          { passive: true },
        )
        stage.addEventListener('touchcancel', () => {
          swipe = null
        })
        stage.addEventListener(
          'touchend',
          (event) => {
            if (!swipe)
              return
            const start = swipe
            swipe = null
            if (start.cancelled || !event.changedTouches || event.changedTouches.length === 0)
              return
            const touch = event.changedTouches[0]
            const dx = touch.clientX - start.x
            const dy = touch.clientY - start.y
            if (Math.abs(dx) < SWIPE_MIN_X || Math.abs(dx) <= Math.abs(dy) * SWIPE_RATIO)
              return
            stepScene(dx < 0 ? 1 : -1, false, true)
          },
          { passive: true },
        )
      }

      syncAutoCycleAttr()
    })

    if (typeof IntersectionObserver !== 'undefined') {
      const observer = new IntersectionObserver(
        (entries) => {
          entries.forEach((entry) => {
            inViewport.set(entry.target, entry.isIntersecting)
            if (entry.target.matches(SCENES)) {
              syncScenes(entry.target, false)
            }
            else {
              entry.target.querySelectorAll('video.lm-managed-video[data-video-role="clip"]').forEach((video) => {
                syncVideo(video, entry.isIntersecting, false)
              })
            }
          })
        },
        { rootMargin: '150px 0px', threshold: 0.05 },
      )
      sceneRoots.forEach(root => observer.observe(root))
      const clipFigures = new Set(standaloneClips.map(v => v.closest('figure') || v))
      clipFigures.forEach(fig => observer.observe(fig))
    }
    else {
      standaloneClips.forEach(v => inViewport.set(v.closest('figure') || v, true))
    }

    if (mq) {
      if (mq.addEventListener)
        mq.addEventListener('change', syncAll)
      // oxlint-disable-next-line typescript/no-deprecated -- Safari before 14 has no `addEventListener` here
      else if (mq.addListener)
        // oxlint-disable-next-line typescript/no-deprecated -- see above
        mq.addListener(syncAll)
    }

    document.addEventListener('visibilitychange', syncAll)

    if (typeof MutationObserver !== 'undefined') {
      let lastIsDark = isDarkTheme()
      new MutationObserver(() => {
        const nextIsDark = isDarkTheme()
        if (nextIsDark === lastIsDark)
          return
        lastIsDark = nextIsDark
        syncAll()
      }).observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['class'],
      })
    }

    syncAll()

    // Fetch the posters of the other scenes once the page finished loading,
    // so that a later switch shows its poster at once. A visitor who asks the
    // browser to save data fetches a poster only when its scene opens
    // (activate above): the other posters weigh about 0.45 MB at 2x.
    const savesData = Boolean(navigator.connection && navigator.connection.saveData)
    if (!savesData) {
      const hydrateRest = () => sceneRoots.forEach(hydratePosters)
      if (document.readyState === 'complete')
        hydrateRest()
      else window.addEventListener('load', hydrateRest, { once: true })
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initAll, { once: true })
  }
  else {
    initAll()
  }
})()
