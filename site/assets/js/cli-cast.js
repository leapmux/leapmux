// Lazy-loading, reduced-motion-aware controller for cli-cast shortcodes.
(function () {
  if (window.__lmCliCastWired)
    return
  window.__lmCliCastWired = true

  let assetsPromise = null

  function loadAsset(element) {
    return new Promise((resolve, reject) => {
      element.onload = resolve
      element.onerror = () => {
        element.remove()
        reject(new Error(`Failed to load ${element.href || element.src}`))
      }
      document.head.appendChild(element)
    })
  }

  function loadPlayerAssets(cssUrl, jsUrl) {
    if (assetsPromise)
      return assetsPromise
    // The player measures its font and padding once, when it mounts.
    const assets = []
    if (cssUrl && !document.querySelector(`link[href="${cssUrl}"]`)) {
      const link = document.createElement('link')
      link.rel = 'stylesheet'
      link.href = cssUrl
      assets.push(loadAsset(link))
    }
    if (!window.AsciinemaPlayer) {
      const script = document.createElement('script')
      script.src = jsUrl
      assets.push(loadAsset(script))
    }
    assetsPromise = Promise.all(assets).then(() => {
      if (!window.AsciinemaPlayer)
        throw new Error('The CLI player did not load.')
      return window.AsciinemaPlayer
    }).catch((error) => {
      assetsPromise = null
      throw error
    })
    return assetsPromise
  }

  function safeCall(promise) {
    if (promise && typeof promise.catch === 'function') {
      promise.catch(() => {})
    }
  }

  function mountPlayer(mount, mq) {
    if (mount.dataset.initialized === 'true')
      return
    mount.dataset.initialized = 'true'

    const cssUrl = mount.dataset.playerCss || ''
    const jsUrl = mount.dataset.playerJs || ''
    const src = mount.dataset.castSrc
    if (!src)
      return

    loadPlayerAssets(cssUrl, jsUrl)
      .then((AsciinemaPlayer) => {
        const reduced = Boolean(mq && mq.matches)
        const opts = {
          theme: 'leapmux',
          fit: 'width',
          autoPlay: false,
          loop: true,
          controls: true,
          terminalFontFamily:
            '"Hack NF", "Hack", "SF Mono", Consolas, ui-monospace, Menlo, Monaco, monospace',
        }
        if (mount.dataset.castCols) {
          const cols = Number.parseInt(mount.dataset.castCols, 10)
          if (Number.isFinite(cols) && cols > 0)
            opts.cols = cols
        }
        if (mount.dataset.castRows) {
          const rows = Number.parseInt(mount.dataset.castRows, 10)
          if (Number.isFinite(rows) && rows > 0)
            opts.rows = rows
        }
        if (reduced && mount.dataset.castPoster) {
          opts.poster = mount.dataset.castPoster
        }

        let intersecting = true
        let userPaused = false
        let player = createPlayer()

        function createPlayer() {
          const current = AsciinemaPlayer.create(src, mount, opts)
          current.addEventListener('pause', () => {
            if (current !== player)
              return
            mount.dataset.playback = 'paused'
            if (intersecting && !(mq && mq.matches))
              userPaused = true
          })
          current.addEventListener('play', () => {
            if (current !== player)
              return
            mount.dataset.playback = 'playing'
            userPaused = false
          })
          return current
        }

        const syncPlayback = () => {
          const nowReduced = Boolean(mq && mq.matches)
          if (!nowReduced && intersecting && !userPaused) {
            safeCall(player.play())
          }
          else {
            safeCall(player.pause())
          }
        }

        // The player reads the canvas palette only when it mounts. A poster
        // has its own timestamp, so restore a position only after playback.
        const root = document.documentElement
        let dark = root.classList.contains('dark')
        new MutationObserver(() => {
          const nextDark = root.classList.contains('dark')
          if (dark === nextDark)
            return
          dark = nextDark
          const { playback } = mount.dataset
          const position = playback ? player.getCurrentTime() : undefined
          player.dispose()
          player = createPlayer()
          if (position !== undefined)
            safeCall(player.seek(position))
          if (playback === 'playing')
            safeCall(player.play())
        }).observe(root, { attributes: true, attributeFilter: ['class'] })

        if (typeof IntersectionObserver !== 'undefined') {
          const playObserver = new IntersectionObserver(
            (entries) => {
              entries.forEach((entry) => {
                intersecting = entry.isIntersecting
                syncPlayback()
              })
            },
            { threshold: 0.2 },
          )
          playObserver.observe(mount)
        }
        else {
          syncPlayback()
        }

        if (mq) {
          const onChange = () => syncPlayback()
          if (mq.addEventListener)
            mq.addEventListener('change', onChange)
          else if (mq.addListener)
            mq.addListener(onChange)
        }
      })
      .catch(() => {
        mount.dataset.initialized = 'false'
      })
  }

  function initAll() {
    const mounts = Array.from(document.querySelectorAll('.lm-cli-cast-mount'))
    if (!mounts.length)
      return
    const mq = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : null

    if (typeof IntersectionObserver !== 'undefined') {
      const lazyObserver = new IntersectionObserver(
        (entries) => {
          entries.forEach((entry) => {
            if (!entry.isIntersecting)
              return
            lazyObserver.unobserve(entry.target)
            mountPlayer(entry.target, mq)
          })
        },
        { rootMargin: '300px 0px', threshold: 0.01 },
      )
      mounts.forEach(mount => lazyObserver.observe(mount))
    }
    else {
      mounts.forEach(mount => mountPlayer(mount, mq))
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initAll, { once: true })
  }
  else {
    initAll()
  }
})()
