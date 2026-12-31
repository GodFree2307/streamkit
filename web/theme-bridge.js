(() => {
  const handlers = {
    init: [],
    screen: [],
    message: [],
    delete: [],
    clear: []
  }

  function emit(kind, payload) {
    const list = handlers[kind]
    if (!list) return
    for (const fn of list) {
      try {
        fn(payload)
      } catch (error) {
        console.error('OpenStreamChat handler error', error)
      }
    }
  }

  window.addEventListener('message', event => {
    if (event.source !== window.parent || !event.data || typeof event.data !== 'object') return
    switch (event.data.type) {
      case 'osd.theme.init':
        emit('init', event.data.payload)
        break
      case 'osd.theme.screen':
        emit('screen', event.data.payload)
        break
      case 'osd.theme.message':
        emit('message', event.data.payload)
        break
      case 'osd.theme.delete':
        emit('delete', event.data.payload)
        break
      case 'osd.theme.clear':
        emit('clear', event.data.payload)
        break
    }
  })

  const allowedEmoteHosts = new Set([
    'static-cdn.jtvnw.net',
    'cdn.7tv.app',
    'cdn.betterttv.net',
    'cdn.frankerfacez.com'
  ])

  function isAllowedEmoteURL(raw) {
    if (typeof raw !== 'string' || !raw) return false
    try {
      const u = new URL(raw)
      return u.protocol === 'https:' && !u.username && !u.password && !u.port && allowedEmoteHosts.has(u.hostname.toLowerCase())
    } catch {
      return false
    }
  }

  function renderMessageContent(container, text, emotes) {
    if (!container) return
    container.replaceChildren()
    const body = typeof text === 'string' ? text : ''
    const chars = Array.from(body)
    const list = Array.isArray(emotes)
      ? emotes
          .filter(em => em && Number.isInteger(em.start) && Number.isInteger(em.end) && em.start >= 0 && em.end > em.start && em.end <= chars.length && isAllowedEmoteURL(em.url))
          .sort((a, b) => a.start - b.start)
      : []
    let cursor = 0
    for (const em of list) {
      if (em.start < cursor) continue
      if (em.start > cursor) {
        container.append(document.createTextNode(chars.slice(cursor, em.start).join('')))
      }
      const code = typeof em.name === 'string' && em.name ? em.name : chars.slice(em.start, em.end).join('')
      const img = document.createElement('img')
      img.className = 'emote'
      img.loading = 'lazy'
      img.decoding = 'async'
      img.alt = code
      img.title = code
      img.src = em.url
      img.addEventListener('error', () => {
        img.replaceWith(document.createTextNode(code))
      }, { once: true })
      container.append(img)
      cursor = em.end
    }
    if (cursor < chars.length) {
      container.append(document.createTextNode(chars.slice(cursor).join('')))
    }
  }

  window.OpenStreamChat = {
    onInit(fn) {
      if (typeof fn === 'function') handlers.init.push(fn)
    },
    onScreenUpdate(fn) {
      if (typeof fn === 'function') handlers.screen.push(fn)
    },
    onMessage(fn) {
      if (typeof fn === 'function') handlers.message.push(fn)
    },
    onDelete(fn) {
      if (typeof fn === 'function') handlers.delete.push(fn)
    },
    onClear(fn) {
      if (typeof fn === 'function') handlers.clear.push(fn)
    },
    setText(el, value) {
      if (el) el.textContent = value == null ? '' : String(value)
    },
    isAllowedEmoteURL,
    renderMessageContent
  }

  if (window.parent !== window) {
    window.parent.postMessage({ type: 'osd.theme.ready' }, '*')
  }
})()
