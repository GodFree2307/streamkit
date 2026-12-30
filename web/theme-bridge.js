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
    }
  }

  if (window.parent !== window) {
    window.parent.postMessage({ type: 'osd.theme.ready' }, '*')
  }
})()
