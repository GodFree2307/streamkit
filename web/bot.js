(() => {
  const permLabels = {
    everyone: 'Все',
    subscriber: 'Подписчики',
    vip: 'VIP',
    moderator: 'Модераторы',
    broadcaster: 'Стример'
  }

  const botStatusText = document.querySelector('#bot-status-text')
  const botScopeText = document.querySelector('#bot-scope-text')
  const botToggle = document.querySelector('#bot-toggle')
  const botStatusRefresh = document.querySelector('#bot-status-refresh')
  const botUpgradeForm = document.querySelector('#bot-upgrade-form')
  const botControlStatus = document.querySelector('#bot-control-status')

  const cmdSearch = document.querySelector('#bot-cmd-search')
  const cmdGroupFilter = document.querySelector('#bot-cmd-group')
  const cmdRefresh = document.querySelector('#bot-cmd-refresh')
  const cmdForm = document.querySelector('#bot-cmd-form')
  const cmdTrigger = document.querySelector('#bot-cmd-trigger')
  const cmdGroupInput = document.querySelector('#bot-cmd-group-input')
  const cmdPerm = document.querySelector('#bot-cmd-perm')
  const cmdCdGlobal = document.querySelector('#bot-cmd-cd-global')
  const cmdCdUser = document.querySelector('#bot-cmd-cd-user')
  const cmdEnabled = document.querySelector('#bot-cmd-enabled')
  const cmdResponse = document.querySelector('#bot-cmd-response')
  const cmdSubmit = document.querySelector('#bot-cmd-submit')
  const cmdCancel = document.querySelector('#bot-cmd-cancel')
  const cmdStatus = document.querySelector('#bot-cmd-status')
  const cmdList = document.querySelector('#bot-cmd-list')
  const builtinsList = document.querySelector('#bot-builtins-list')

  const timerForm = document.querySelector('#bot-timer-form')
  const timerName = document.querySelector('#bot-timer-name')
  const timerInterval = document.querySelector('#bot-timer-interval')
  const timerLines = document.querySelector('#bot-timer-lines')
  const timerLive = document.querySelector('#bot-timer-live')
  const timerEnabled = document.querySelector('#bot-timer-enabled')
  const timerMessage = document.querySelector('#bot-timer-message')
  const timerSubmit = document.querySelector('#bot-timer-submit')
  const timerCancel = document.querySelector('#bot-timer-cancel')
  const timerStatus = document.querySelector('#bot-timer-status')
  const timerList = document.querySelector('#bot-timer-list')

  const repliesForm = document.querySelector('#bot-replies-form')
  const repliesList = document.querySelector('#bot-replies-list')
  const repliesSave = document.querySelector('#bot-replies-save')
  const repliesStatus = document.querySelector('#bot-replies-status')

  let botEnabled = true
  let editingCmdId = ''
  let editingTimerId = ''
  let cmdReqId = 0
  let searchDebounce = null
  let replyControls = []

  const deleteTimers = new Map()

  function clearDeleteArmed(key) {
    const entry = deleteTimers.get(key)
    if (!entry) return
    clearTimeout(entry.timer)
    entry.btn.classList.remove('is-confirm')
    entry.btn.textContent = 'Удалить'
    deleteTimers.delete(key)
  }

  function handleConfirmDelete(key, btn, statusEl, promptText, onConfirm) {
    if (!deleteTimers.has(key)) {
      btn.classList.add('is-confirm')
      btn.textContent = 'Точно удалить?'
      statusEl.textContent = promptText
      const timer = setTimeout(() => clearDeleteArmed(key), 5000)
      deleteTimers.set(key, { timer, btn })
      return
    }
    clearDeleteArmed(key)
    onConfirm()
  }

  function createBadge(text, extraClass) {
    const badge = document.createElement('span')
    badge.className = extraClass ? `history-badge ${extraClass}` : 'history-badge'
    badge.textContent = text
    return badge
  }

  function createEmptyItem(text) {
    const li = document.createElement('li')
    li.className = 'history-empty'
    li.textContent = text
    return li
  }

  function formatInterval(sec) {
    const n = Number(sec) || 0
    if (n >= 60 && n % 60 === 0) {
      return `${n} с (${n / 60} мин)`
    }
    return `${n} с`
  }

  function renderBotStatus(data) {
    if (!data || typeof data !== 'object') return
    botEnabled = Boolean(data.enabled)
    const parts = [botEnabled ? 'Бот включён' : 'Бот на паузе']
    if (data.connected && data.login) {
      parts.push(`канал @${data.login}`)
    } else if (data.connected) {
      parts.push('Twitch подключён')
    } else {
      parts.push('Twitch не подключён')
    }
    parts.push(`в очереди: ${Number(data.queueDepth) || 0}`)
    parts.push(`отправлено: ${Number(data.sentCount) || 0}`)
    if (typeof data.lastError === 'string' && data.lastError) {
      parts.push(`ошибка: ${data.lastError}`)
    }
    botStatusText.textContent = parts.join(' · ')
    botToggle.textContent = botEnabled ? 'Поставить на паузу' : 'Включить бота'
    botToggle.disabled = false
  }

  async function loadBotStatus() {
    try {
      const response = await fetch('/bot/status', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      renderBotStatus(await response.json())
    } catch {
      botStatusText.textContent = 'Не удалось загрузить статус чат-бота.'
    }
  }

  async function loadTwitchScopes() {
    try {
      const response = await fetch('/twitch/status', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      const scopes = Array.isArray(data.scopes) ? data.scopes : []
      const hasSession = Boolean(data.session)
      const hasWrite = hasSession && scopes.includes('user:write:chat')
      botUpgradeForm.hidden = !hasSession || hasWrite
      if (!hasSession) {
        botScopeText.textContent = 'Право отправки (user:write:chat): сначала подключите Twitch на вкладке «Оверлей и настройки».'
      } else if (hasWrite) {
        botScopeText.textContent = 'Право отправки (user:write:chat): выдано.'
      } else {
        botScopeText.textContent = 'Право отправки (user:write:chat): не выдано — бот обрабатывает команды, но не сможет отправлять ответы в чат.'
      }
    } catch {
      botScopeText.textContent = 'Не удалось проверить права Twitch.'
      botUpgradeForm.hidden = true
    }
  }

  botToggle.addEventListener('click', async () => {
    botToggle.disabled = true
    botControlStatus.textContent = ''
    try {
      const response = await fetch('/bot/status', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled: !botEnabled })
      })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      renderBotStatus(data)
      botControlStatus.textContent = data.enabled ? 'Чат-бот включён.' : 'Чат-бот поставлен на паузу.'
    } catch {
      botControlStatus.textContent = 'Не удалось изменить состояние чат-бота.'
      botToggle.disabled = false
    }
  })

  botStatusRefresh.addEventListener('click', () => {
    botControlStatus.textContent = ''
    loadBotStatus()
    loadTwitchScopes()
  })

  function resetCmdForm() {
    editingCmdId = ''
    cmdTrigger.value = ''
    cmdGroupInput.value = ''
    cmdPerm.value = 'everyone'
    cmdCdGlobal.value = '5'
    cmdCdUser.value = '15'
    cmdEnabled.checked = true
    cmdResponse.value = ''
    cmdSubmit.textContent = 'Добавить команду'
    cmdCancel.hidden = true
  }

  function startEditCommand(cmd) {
    editingCmdId = cmd.id
    cmdTrigger.value = cmd.trigger || ''
    cmdGroupInput.value = cmd.group || ''
    cmdPerm.value = permLabels[cmd.permission] ? cmd.permission : 'everyone'
    cmdCdGlobal.value = String(cmd.cooldownGlobal ?? 5)
    cmdCdUser.value = String(cmd.cooldownUser ?? 15)
    cmdEnabled.checked = Boolean(cmd.enabled)
    cmdResponse.value = cmd.response || ''
    cmdSubmit.textContent = 'Сохранить изменения'
    cmdCancel.hidden = false
    cmdStatus.textContent = `Редактирование команды ${cmd.trigger}.`
    cmdTrigger.focus()
  }

  function syncGroupFilter(groups) {
    const prev = cmdGroupFilter.value
    cmdGroupFilter.replaceChildren()
    const allOpt = document.createElement('option')
    allOpt.value = ''
    allOpt.textContent = 'Все группы'
    cmdGroupFilter.append(allOpt)
    const list = Array.isArray(groups) ? groups : []
    for (const g of list) {
      const opt = document.createElement('option')
      opt.value = g
      opt.textContent = g
      cmdGroupFilter.append(opt)
    }
    if (prev && list.includes(prev)) {
      cmdGroupFilter.value = prev
    } else {
      cmdGroupFilter.value = ''
    }
  }

  function buildCommandItem(cmd) {
    const li = document.createElement('li')
    li.className = 'bot-item'
    if (!cmd.enabled) li.classList.add('is-disabled')

    const head = document.createElement('div')
    head.className = 'bot-item-head'

    const title = document.createElement('span')
    title.className = 'bot-item-title'
    title.textContent = cmd.trigger
    head.append(title)

    if (cmd.group) {
      head.append(createBadge(cmd.group))
    }
    head.append(createBadge(permLabels[cmd.permission] || cmd.permission))
    if (!cmd.enabled) {
      head.append(createBadge('выключена', 'is-deleted'))
    }

    const meta = document.createElement('span')
    meta.className = 'bot-item-meta'
    meta.textContent = `кд: ${cmd.cooldownGlobal}с / ${cmd.cooldownUser}с · вызовов: ${cmd.usageCount || 0}`
    head.append(meta)

    const text = document.createElement('div')
    text.className = 'bot-item-text'
    text.textContent = cmd.response

    const actions = document.createElement('div')
    actions.className = 'bot-item-actions'

    const editBtn = document.createElement('button')
    editBtn.type = 'button'
    editBtn.className = 'button-secondary'
    editBtn.textContent = 'Изменить'
    editBtn.addEventListener('click', () => startEditCommand(cmd))

    const toggleBtn = document.createElement('button')
    toggleBtn.type = 'button'
    toggleBtn.className = 'button-secondary'
    toggleBtn.textContent = cmd.enabled ? 'Выключить' : 'Включить'
    toggleBtn.addEventListener('click', async () => {
      toggleBtn.disabled = true
      try {
        const response = await fetch(`/bot/commands/${encodeURIComponent(cmd.id)}`, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            trigger: cmd.trigger,
            response: cmd.response,
            group: cmd.group || '',
            permission: cmd.permission || 'everyone',
            cooldownGlobal: cmd.cooldownGlobal ?? 5,
            cooldownUser: cmd.cooldownUser ?? 15,
            enabled: !cmd.enabled
          })
        })
        if (!response.ok) throw new Error(response.status)
        cmdStatus.textContent = cmd.enabled ? `Команда ${cmd.trigger} выключена.` : `Команда ${cmd.trigger} включена.`
        await loadCommands(true)
      } catch {
        cmdStatus.textContent = `Не удалось обновить команду ${cmd.trigger}.`
        toggleBtn.disabled = false
      }
    })

    const delKey = `cmd:${cmd.id}`
    const delBtn = document.createElement('button')
    delBtn.type = 'button'
    delBtn.className = 'button-danger'
    delBtn.textContent = 'Удалить'
    delBtn.addEventListener('click', () => {
      handleConfirmDelete(
        delKey,
        delBtn,
        cmdStatus,
        `Нажмите ещё раз, чтобы удалить команду ${cmd.trigger}.`,
        async () => {
          delBtn.disabled = true
          try {
            const response = await fetch(`/bot/commands/${encodeURIComponent(cmd.id)}`, { method: 'DELETE' })
            if (!response.ok) throw new Error(response.status)
            if (editingCmdId === cmd.id) resetCmdForm()
            cmdStatus.textContent = `Команда ${cmd.trigger} удалена.`
            await loadCommands(true)
          } catch {
            cmdStatus.textContent = `Не удалось удалить команду ${cmd.trigger}.`
            delBtn.disabled = false
          }
        }
      )
    })

    actions.append(editBtn, toggleBtn, delBtn)
    li.append(head, text, actions)
    return li
  }

  function buildBuiltinItem(b) {
    const li = document.createElement('li')
    li.className = 'bot-item'

    const head = document.createElement('div')
    head.className = 'bot-item-head'

    const title = document.createElement('span')
    title.className = 'bot-item-title'
    title.textContent = b.trigger
    head.append(title)

    if (b.group) head.append(createBadge(b.group, 'is-bot'))
    head.append(createBadge(permLabels[b.permission] || b.permission))

    const meta = document.createElement('span')
    meta.className = 'bot-item-meta'
    meta.textContent = `кд: ${b.cooldownGlobal}с / ${b.cooldownUser}с`
    head.append(meta)

    const desc = document.createElement('div')
    desc.className = 'bot-item-meta'
    desc.textContent = b.description || ''

    li.append(head, desc)
    return li
  }

  async function loadCommands(keepStatus = false) {
    const reqId = ++cmdReqId
    if (!keepStatus) cmdStatus.textContent = ''
    const params = new URLSearchParams()
    const q = cmdSearch.value.trim()
    const grp = cmdGroupFilter.value.trim()
    if (q) params.set('q', q)
    if (grp) params.set('group', grp)
    try {
      const qs = params.toString()
      const response = await fetch(qs ? `/bot/commands?${qs}` : '/bot/commands', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      if (reqId !== cmdReqId) return

      syncGroupFilter(data.groups)

      const cmds = Array.isArray(data.commands) ? data.commands : []
      cmdList.replaceChildren()
      if (cmds.length === 0) {
        cmdList.append(createEmptyItem(q || grp ? 'Команды по выбранному фильтру не найдены.' : 'Пользовательских команд пока нет.'))
      } else {
        for (const cmd of cmds) {
          cmdList.append(buildCommandItem(cmd))
        }
      }

      const builtins = Array.isArray(data.builtins) ? data.builtins : []
      builtinsList.replaceChildren()
      if (builtins.length === 0) {
        builtinsList.append(createEmptyItem('Встроенных команд нет.'))
      } else {
        for (const b of builtins) {
          builtinsList.append(buildBuiltinItem(b))
        }
      }
    } catch {
      if (reqId === cmdReqId) {
        cmdStatus.textContent = 'Не удалось загрузить команды.'
      }
    }
  }

  cmdForm.addEventListener('submit', async event => {
    event.preventDefault()
    cmdSubmit.disabled = true
    cmdStatus.textContent = ''
    const payload = {
      trigger: cmdTrigger.value.trim(),
      response: cmdResponse.value.trim(),
      group: cmdGroupInput.value.trim(),
      permission: cmdPerm.value,
      cooldownGlobal: Number.parseInt(cmdCdGlobal.value, 10) || 0,
      cooldownUser: Number.parseInt(cmdCdUser.value, 10) || 0,
      enabled: cmdEnabled.checked
    }
    const isEdit = Boolean(editingCmdId)
    const endpoint = isEdit ? `/bot/commands/${encodeURIComponent(editingCmdId)}` : '/bot/commands'
    const method = isEdit ? 'PUT' : 'POST'
    try {
      const response = await fetch(endpoint, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (response.status === 409) {
        cmdStatus.textContent = 'Такой триггер уже существует или занят встроенной командой.'
        return
      }
      if (!response.ok) {
        cmdStatus.textContent = 'Проверьте поля команды (триггер начинается с !, без пробелов).'
        return
      }
      const saved = await response.json()
      resetCmdForm()
      cmdStatus.textContent = isEdit ? `Команда ${saved.trigger} сохранена.` : `Команда ${saved.trigger} добавлена.`
      await loadCommands(true)
    } catch {
      cmdStatus.textContent = 'Не удалось сохранить команду.'
    } finally {
      cmdSubmit.disabled = false
    }
  })

  cmdCancel.addEventListener('click', () => {
    resetCmdForm()
    cmdStatus.textContent = ''
  })

  cmdSearch.addEventListener('input', () => {
    if (searchDebounce) clearTimeout(searchDebounce)
    searchDebounce = setTimeout(() => {
      searchDebounce = null
      loadCommands(true)
    }, 200)
  })
  cmdGroupFilter.addEventListener('change', () => loadCommands(true))
  cmdRefresh.addEventListener('click', () => loadCommands(false))

  function resetTimerForm() {
    editingTimerId = ''
    timerName.value = ''
    timerInterval.value = '15'
    timerLines.value = '5'
    timerLive.checked = true
    timerEnabled.checked = true
    timerMessage.value = ''
    timerSubmit.textContent = 'Добавить таймер'
    timerCancel.hidden = true
  }

  function startEditTimer(t) {
    editingTimerId = t.id
    timerName.value = t.name || ''
    timerInterval.value = String(Math.max(1, Math.round((Number(t.intervalSeconds) || 900) / 60)))
    timerLines.value = String(t.minChatLines ?? 5)
    timerLive.checked = Boolean(t.onlyWhenLive)
    timerEnabled.checked = Boolean(t.enabled)
    timerMessage.value = t.message || ''
    timerSubmit.textContent = 'Сохранить изменения'
    timerCancel.hidden = false
    timerStatus.textContent = `Редактирование таймера «${t.name}».`
    timerName.focus()
  }

  function buildTimerItem(t) {
    const li = document.createElement('li')
    li.className = 'bot-item'
    if (!t.enabled) li.classList.add('is-disabled')

    const head = document.createElement('div')
    head.className = 'bot-item-head'

    const title = document.createElement('span')
    title.className = 'bot-item-title'
    title.textContent = t.name
    head.append(title)

    if (t.onlyWhenLive) head.append(createBadge('только в эфире', 'is-bot'))
    if (!t.enabled) head.append(createBadge('выключен', 'is-deleted'))

    const meta = document.createElement('span')
    meta.className = 'bot-item-meta'
    meta.textContent = `интервал: ${formatInterval(t.intervalSeconds)} · мин. сообщений: ${t.minChatLines || 0}`
    head.append(meta)

    const text = document.createElement('div')
    text.className = 'bot-item-text'
    text.textContent = t.message

    const actions = document.createElement('div')
    actions.className = 'bot-item-actions'

    const editBtn = document.createElement('button')
    editBtn.type = 'button'
    editBtn.className = 'button-secondary'
    editBtn.textContent = 'Изменить'
    editBtn.addEventListener('click', () => startEditTimer(t))

    const toggleBtn = document.createElement('button')
    toggleBtn.type = 'button'
    toggleBtn.className = 'button-secondary'
    toggleBtn.textContent = t.enabled ? 'Выключить' : 'Включить'
    toggleBtn.addEventListener('click', async () => {
      toggleBtn.disabled = true
      try {
        const response = await fetch(`/bot/timers/${encodeURIComponent(t.id)}`, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            name: t.name,
            message: t.message,
            intervalSeconds: t.intervalSeconds,
            minChatLines: t.minChatLines,
            onlyWhenLive: Boolean(t.onlyWhenLive),
            enabled: !t.enabled
          })
        })
        if (!response.ok) throw new Error(response.status)
        timerStatus.textContent = t.enabled ? `Таймер «${t.name}» выключен.` : `Таймер «${t.name}» включён.`
        await loadTimers(true)
      } catch {
        timerStatus.textContent = `Не удалось обновить таймер «${t.name}».`
        toggleBtn.disabled = false
      }
    })

    const delKey = `timer:${t.id}`
    const delBtn = document.createElement('button')
    delBtn.type = 'button'
    delBtn.className = 'button-danger'
    delBtn.textContent = 'Удалить'
    delBtn.addEventListener('click', () => {
      handleConfirmDelete(
        delKey,
        delBtn,
        timerStatus,
        `Нажмите ещё раз, чтобы удалить таймер «${t.name}».`,
        async () => {
          delBtn.disabled = true
          try {
            const response = await fetch(`/bot/timers/${encodeURIComponent(t.id)}`, { method: 'DELETE' })
            if (!response.ok) throw new Error(response.status)
            if (editingTimerId === t.id) resetTimerForm()
            timerStatus.textContent = `Таймер «${t.name}» удалён.`
            await loadTimers(true)
          } catch {
            timerStatus.textContent = `Не удалось удалить таймер «${t.name}».`
            delBtn.disabled = false
          }
        }
      )
    })

    actions.append(editBtn, toggleBtn, delBtn)
    li.append(head, text, actions)
    return li
  }

  async function loadTimers(keepStatus = false) {
    if (!keepStatus) timerStatus.textContent = ''
    try {
      const response = await fetch('/bot/timers', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      const timers = Array.isArray(data.timers) ? data.timers : []
      timerList.replaceChildren()
      if (timers.length === 0) {
        timerList.append(createEmptyItem('Таймеров пока нет.'))
      } else {
        for (const t of timers) {
          timerList.append(buildTimerItem(t))
        }
      }
    } catch {
      timerStatus.textContent = 'Не удалось загрузить таймеры.'
    }
  }

  timerForm.addEventListener('submit', async event => {
    event.preventDefault()
    timerSubmit.disabled = true
    timerStatus.textContent = ''
    const minutes = Number.parseInt(timerInterval.value, 10) || 0
    const payload = {
      name: timerName.value.trim(),
      message: timerMessage.value.trim(),
      intervalSeconds: minutes * 60,
      minChatLines: Number.parseInt(timerLines.value, 10) || 0,
      onlyWhenLive: timerLive.checked,
      enabled: timerEnabled.checked
    }
    const isEdit = Boolean(editingTimerId)
    const endpoint = isEdit ? `/bot/timers/${encodeURIComponent(editingTimerId)}` : '/bot/timers'
    const method = isEdit ? 'PUT' : 'POST'
    try {
      const response = await fetch(endpoint, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!response.ok) {
        timerStatus.textContent = 'Проверьте поля таймера (интервал от 1 до 1440 мин).'
        return
      }
      const saved = await response.json()
      resetTimerForm()
      timerStatus.textContent = isEdit ? `Таймер «${saved.name}» сохранён.` : `Таймер «${saved.name}» добавлен.`
      await loadTimers(true)
    } catch {
      timerStatus.textContent = 'Не удалось сохранить таймер.'
    } finally {
      timerSubmit.disabled = false
    }
  })

  timerCancel.addEventListener('click', () => {
    resetTimerForm()
    timerStatus.textContent = ''
  })

  function renderReplies(replies) {
    repliesList.replaceChildren()
    replyControls = []
    if (!Array.isArray(replies) || replies.length === 0) {
      repliesList.append(createEmptyItem('Шаблоны автоответов недоступны.'))
      return
    }
    for (const r of replies) {
      const li = document.createElement('li')
      li.className = 'bot-item bot-reply-row'

      const head = document.createElement('div')
      head.className = 'bot-item-head'

      const label = document.createElement('label')
      label.className = 'checkbox-row'
      const box = document.createElement('input')
      box.type = 'checkbox'
      box.checked = Boolean(r.enabled)
      box.dataset.eventType = r.eventType
      const labelText = document.createElement('span')
      labelText.textContent = r.label || r.eventType
      label.append(box, labelText)
      head.append(label)

      head.append(createBadge(r.eventType))

      const input = document.createElement('textarea')
      input.rows = 2
      input.maxLength = 450
      input.value = r.template || ''
      input.setAttribute('aria-label', `Шаблон ответа для ${r.label || r.eventType}`)

      li.append(head, input)
      repliesList.append(li)
      replyControls.push({ eventType: r.eventType, box, input })
    }
  }

  async function loadReplies(keepStatus = false) {
    if (!keepStatus) repliesStatus.textContent = ''
    try {
      const response = await fetch('/bot/replies', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      renderReplies(data.replies)
    } catch {
      repliesStatus.textContent = 'Не удалось загрузить автоответы.'
    }
  }

  repliesForm.addEventListener('submit', async event => {
    event.preventDefault()
    repliesSave.disabled = true
    repliesStatus.textContent = ''
    const replies = replyControls.map(item => ({
      eventType: item.eventType,
      template: item.input.value.trim(),
      enabled: item.box.checked
    }))
    try {
      const response = await fetch('/bot/replies', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ replies })
      })
      if (!response.ok) {
        repliesStatus.textContent = 'Не удалось сохранить автоответы. Проверьте длину шаблонов (до 450 символов).'
        return
      }
      const data = await response.json()
      renderReplies(data.replies)
      repliesStatus.textContent = 'Автоответы сохранены.'
    } catch {
      repliesStatus.textContent = 'Не удалось сохранить автоответы.'
    } finally {
      repliesSave.disabled = false
    }
  })

  function loadAll() {
    loadBotStatus()
    loadTwitchScopes()
    loadCommands(true)
    loadTimers(true)
    loadReplies(true)
  }

  // Clickable variable chips insert placeholders at the cursor in command response textarea.
  for (const btn of document.querySelectorAll('.var-chip')) {
    btn.addEventListener('click', () => {
      const token = btn.dataset.var || ''
      if (!token) return
      const start = cmdResponse.selectionStart ?? cmdResponse.value.length
      const end = cmdResponse.selectionEnd ?? start
      cmdResponse.value = cmdResponse.value.slice(0, start) + token + cmdResponse.value.slice(end)
      cmdResponse.focus()
      cmdResponse.setSelectionRange(start + token.length, start + token.length)
    })
  }

  // One-click starter command presets prefill the command form cleanly.
  const cmdPresets = {
    discord: { trigger: '!discord', group: 'links', response: 'Привет, {user}! Наш Discord: https://discord.gg/...' },
    tg: { trigger: '!tg', group: 'links', response: 'Наш Telegram-канал: https://t.me/...' },
    uptime: { trigger: '!uptime', group: 'info', response: 'Стрим идёт: {uptime}. Сейчас смотрят: {viewers}.' }
  }
  for (const btn of document.querySelectorAll('[data-cmd-preset]')) {
    btn.addEventListener('click', () => {
      const p = cmdPresets[btn.dataset.cmdPreset]
      if (!p) return
      resetCmdForm()
      cmdTrigger.value = p.trigger
      cmdGroupInput.value = p.group
      cmdResponse.value = p.response
      cmdStatus.textContent = `Шаблон ${p.trigger} подставлен — проверьте текст и нажмите «Добавить команду».`
      cmdResponse.focus()
    })
  }

  // Quick minute presets for timers.
  for (const btn of document.querySelectorAll('[data-timer-preset]')) {
    btn.addEventListener('click', () => {
      timerInterval.value = btn.dataset.timerPreset
    })
  }

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-bot') {
      loadAll()
    }
  })

  loadAll()
})()
