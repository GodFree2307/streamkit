(() => {
  const hexColor = /^#[0-9a-fA-F]{6}$/
  const validBotLogin = /^[a-z0-9_-]{1,40}$/
  const maxCustomBots = 200

  const tabOverview = document.querySelector('#tab-overview')
  const tabHistory = document.querySelector('#tab-history')
  const panelOverview = document.querySelector('#panel-overview')
  const panelHistory = document.querySelector('#panel-history')

  const botsForm = document.querySelector('#bots-form')
  const botsUseDefaults = document.querySelector('#bots-use-defaults')
  const botsDefaultsList = document.querySelector('#bots-defaults-list')
  const botsCustomInput = document.querySelector('#bots-custom-input')
  const botsAdd = document.querySelector('#bots-add')
  const botsCustomList = document.querySelector('#bots-custom-list')
  const botsSave = document.querySelector('#bots-save')
  const botsStatus = document.querySelector('#bots-status')

  const historyFilters = document.querySelector('#history-filters')
  const historyQuery = document.querySelector('#history-q')
  const historyAuthor = document.querySelector('#history-author')
  const historyKind = document.querySelector('#history-kind')
  const historyIncludeBots = document.querySelector('#history-include-bots')
  const historyIncludeDeleted = document.querySelector('#history-include-deleted')
  const historyRefresh = document.querySelector('#history-refresh')
  const historyClear = document.querySelector('#history-clear')
  const historyStatus = document.querySelector('#history-status')
  const historyMeta = document.querySelector('#history-meta')
  const historyList = document.querySelector('#history-list')
  const historyMore = document.querySelector('#history-more')

  const botState = {
    useDefaults: true,
    defaults: [],
    disabledDefaults: new Set(),
    custom: []
  }

  let nextBefore = 0
  let hasLoadedOlder = false
  let historyReqId = 0
  let refreshTimer = null
  let clearConfirmTimer = null
  let clearConfirmArmed = false

  function selectTab(target) {
    const showHistory = target === 'history'
    tabOverview.setAttribute('aria-selected', String(!showHistory))
    tabHistory.setAttribute('aria-selected', String(showHistory))
    panelOverview.hidden = showHistory
    panelHistory.hidden = !showHistory
    if (showHistory) {
      loadHistory(false)
    }
  }

  tabOverview.addEventListener('click', () => selectTab('overview'))
  tabHistory.addEventListener('click', () => selectTab('history'))

  function normalizeBotLogin(raw) {
    const login = String(raw || '').trim().replace(/^@+/, '').toLowerCase()
    return validBotLogin.test(login) ? login : ''
  }

  function renderBotFilter() {
    botsUseDefaults.checked = botState.useDefaults
    botsDefaultsList.classList.toggle('is-disabled', !botState.useDefaults)
    botsDefaultsList.replaceChildren()
    for (const login of botState.defaults) {
      const label = document.createElement('label')
      label.className = 'checkbox-row'
      const box = document.createElement('input')
      box.type = 'checkbox'
      box.checked = !botState.disabledDefaults.has(login)
      box.disabled = !botState.useDefaults
      box.addEventListener('change', () => {
        if (box.checked) {
          botState.disabledDefaults.delete(login)
        } else {
          botState.disabledDefaults.add(login)
        }
      })
      const name = document.createElement('span')
      name.textContent = login
      label.append(box, name)
      botsDefaultsList.append(label)
    }

    botsCustomList.replaceChildren()
    for (const login of botState.custom) {
      const item = document.createElement('li')
      item.className = 'chip'
      const text = document.createElement('span')
      text.textContent = login
      const remove = document.createElement('button')
      remove.type = 'button'
      remove.textContent = '×'
      remove.setAttribute('aria-label', `Удалить бота ${login}`)
      remove.addEventListener('click', () => {
        botState.custom = botState.custom.filter(entry => entry !== login)
        renderBotFilter()
      })
      item.append(text, remove)
      botsCustomList.append(item)
    }
  }

  function applyBotState(data) {
    botState.useDefaults = Boolean(data.useDefaults)
    botState.defaults = Array.isArray(data.defaults) ? data.defaults : []
    botState.disabledDefaults = new Set(Array.isArray(data.disabledDefaults) ? data.disabledDefaults : [])
    botState.custom = Array.isArray(data.custom) ? data.custom : []
    renderBotFilter()
  }

  async function loadBotFilter() {
    try {
      const response = await fetch('/settings/bots', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      applyBotState(await response.json())
    } catch {
      botsStatus.textContent = 'Не удалось загрузить фильтр ботов.'
    } finally {
      botsSave.disabled = false
    }
  }

  function addCustomBot() {
    const login = normalizeBotLogin(botsCustomInput.value)
    if (!login) {
      botsStatus.textContent = 'Укажите корректный логин (1–40 символов: латиница, цифры, _ и -).'
      return
    }
    if (botState.custom.includes(login)) {
      botsCustomInput.value = ''
      botsStatus.textContent = `Бот ${login} уже есть в списке.`
      return
    }
    if (botState.custom.length >= maxCustomBots) {
      botsStatus.textContent = `Можно добавить не более ${maxCustomBots} пользовательских ботов.`
      return
    }
    botState.custom.push(login)
    botState.custom.sort()
    botsCustomInput.value = ''
    botsStatus.textContent = `Бот ${login} добавлен. Нажмите «Сохранить фильтр ботов».`
    renderBotFilter()
  }

  botsUseDefaults.addEventListener('change', () => {
    botState.useDefaults = botsUseDefaults.checked
    renderBotFilter()
  })

  botsAdd.addEventListener('click', addCustomBot)
  botsCustomInput.addEventListener('keydown', event => {
    if (event.key === 'Enter') {
      event.preventDefault()
      addCustomBot()
    }
  })

  botsForm.addEventListener('submit', async event => {
    event.preventDefault()
    botsSave.disabled = true
    botsStatus.textContent = ''
    try {
      const response = await fetch('/settings/bots', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          useDefaults: botState.useDefaults,
          disabledDefaults: Array.from(botState.disabledDefaults),
          custom: botState.custom
        })
      })
      if (!response.ok) throw new Error(response.status)
      applyBotState(await response.json())
      botsStatus.textContent = 'Фильтр ботов сохранён.'
      if (!panelHistory.hidden) {
        loadHistory(false)
      }
    } catch {
      botsStatus.textContent = 'Не удалось сохранить фильтр ботов.'
    } finally {
      botsSave.disabled = false
    }
  })

  function formatTimestamp(raw) {
    if (typeof raw !== 'string' || !raw) return ''
    const date = new Date(raw)
    if (Number.isNaN(date.getTime())) return raw
    return date.toLocaleString('ru-RU', {
      day: '2-digit',
      month: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit'
    })
  }

  function buildHistoryItem(msg) {
    const kind = msg.kind === 'action' || msg.kind === 'system' ? msg.kind : 'chat'
    const item = document.createElement('li')
    item.className = `history-item kind-${kind}`
    if (msg.deleted) item.classList.add('is-deleted')

    const head = document.createElement('div')
    head.className = 'history-head'

    const time = document.createElement('span')
    time.className = 'history-time'
    time.textContent = formatTimestamp(msg.timestamp)
    head.append(time)

    const author = document.createElement('b')
    author.className = 'history-author'
    if (typeof msg.color === 'string' && hexColor.test(msg.color)) {
      author.style.color = msg.color
    }
    author.textContent = typeof msg.author === 'string' && msg.author ? msg.author : 'Demo'
    head.append(author)

    if (typeof msg.login === 'string' && msg.login && msg.login.toLowerCase() !== author.textContent.toLowerCase()) {
      const login = document.createElement('span')
      login.className = 'history-login'
      login.textContent = `@${msg.login}`
      head.append(login)
    }

    if (kind === 'action' || kind === 'system') {
      const badge = document.createElement('span')
      badge.className = 'history-badge'
      badge.textContent = kind === 'action' ? 'действие' : 'система'
      head.append(badge)
    }

    if (msg.isBot) {
      const badge = document.createElement('span')
      badge.className = 'history-badge is-bot'
      badge.textContent = 'бот'
      head.append(badge)
    }

    if (msg.deleted) {
      const badge = document.createElement('span')
      badge.className = 'history-badge is-deleted'
      badge.textContent = 'удалено'
      head.append(badge)
    }

    item.append(head)

    if (msg.replyTo && typeof msg.replyTo === 'object' && typeof msg.replyTo.author === 'string' && msg.replyTo.author) {
      const reply = document.createElement('div')
      reply.className = 'history-reply'
      const body = typeof msg.replyTo.text === 'string' ? msg.replyTo.text : ''
      reply.textContent = body ? `↳ ${msg.replyTo.author}: ${body}` : `↳ ${msg.replyTo.author}`
      item.append(reply)
    }

    const text = document.createElement('div')
    text.className = 'history-text'
    text.textContent = typeof msg.text === 'string' ? msg.text : ''
    item.append(text)

    return item
  }

  function buildHistoryParams(append) {
    const params = new URLSearchParams()
    const q = historyQuery.value.trim()
    const author = historyAuthor.value.trim()
    if (q) params.set('q', q)
    if (author) params.set('author', author)
    if (historyKind.value) params.set('kind', historyKind.value)
    params.set('includeBots', String(historyIncludeBots.checked))
    params.set('includeDeleted', String(historyIncludeDeleted.checked))
    params.set('limit', '50')
    if (append && nextBefore > 0) {
      params.set('before', String(nextBefore))
    }
    return params
  }

  async function loadHistory(append, keepStatus = false) {
    const reqId = ++historyReqId
    if (!keepStatus) historyStatus.textContent = ''
    historyMore.disabled = true
    try {
      const response = await fetch(`/chat/history?${buildHistoryParams(append).toString()}`, { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const page = await response.json()
      if (reqId !== historyReqId) return

      const messages = Array.isArray(page.messages) ? page.messages : []
      if (!append) {
        historyList.replaceChildren()
        hasLoadedOlder = false
      } else {
        hasLoadedOlder = true
      }

      if (!append && messages.length === 0) {
        const empty = document.createElement('li')
        empty.className = 'history-empty'
        empty.textContent = 'Сообщений по выбранным фильтрам пока нет.'
        historyList.append(empty)
      } else {
        const fragment = document.createDocumentFragment()
        for (const msg of messages) {
          fragment.append(buildHistoryItem(msg))
        }
        historyList.append(fragment)
      }

      const shown = historyList.querySelectorAll('.history-item').length
      const total = Number.isInteger(page.total) ? page.total : shown
      historyMeta.textContent = `Показано ${shown} из ${total}`
      nextBefore = page.hasMore && Number.isInteger(page.nextBefore) ? page.nextBefore : 0
      historyMore.hidden = !page.hasMore || nextBefore <= 0
    } catch {
      if (reqId === historyReqId) {
        historyStatus.textContent = 'Не удалось загрузить историю чата.'
      }
    } finally {
      if (reqId === historyReqId) {
        historyMore.disabled = false
      }
    }
  }

  function resetClearConfirm() {
    clearConfirmArmed = false
    historyClear.classList.remove('is-confirm')
    historyClear.textContent = 'Очистить историю'
    if (clearConfirmTimer) {
      clearTimeout(clearConfirmTimer)
      clearConfirmTimer = null
    }
  }

  historyFilters.addEventListener('submit', event => {
    event.preventDefault()
    resetClearConfirm()
    loadHistory(false)
  })
  historyKind.addEventListener('change', () => {
    resetClearConfirm()
    loadHistory(false)
  })
  historyIncludeBots.addEventListener('change', () => {
    resetClearConfirm()
    loadHistory(false)
  })
  historyIncludeDeleted.addEventListener('change', () => {
    resetClearConfirm()
    loadHistory(false)
  })
  historyRefresh.addEventListener('click', () => {
    resetClearConfirm()
    loadHistory(false)
  })
  historyMore.addEventListener('click', () => {
    loadHistory(true)
  })

  historyClear.addEventListener('click', async () => {
    if (!clearConfirmArmed) {
      clearConfirmArmed = true
      historyClear.classList.add('is-confirm')
      historyClear.textContent = 'Точно очистить всё?'
      historyStatus.textContent = 'Нажмите кнопку ещё раз, чтобы безвозвратно удалить всю историю.'
      clearConfirmTimer = setTimeout(resetClearConfirm, 5000)
      return
    }
    resetClearConfirm()
    historyClear.disabled = true
    historyStatus.textContent = ''
    try {
      const response = await fetch('/chat/history', { method: 'DELETE' })
      if (!response.ok) throw new Error(response.status)
      historyStatus.textContent = 'История чата очищена.'
      await loadHistory(false, true)
    } catch {
      historyStatus.textContent = 'Не удалось очистить историю чата.'
    } finally {
      historyClear.disabled = false
    }
  })

  window.addEventListener('osd:chat-changed', () => {
    if (panelHistory.hidden || hasLoadedOlder) return
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => {
      refreshTimer = null
      if (!panelHistory.hidden && !hasLoadedOlder) {
        loadHistory(false, true)
      }
    }, 300)
  })

  loadBotFilter()
})()
