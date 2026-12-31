(() => {
  const twitchSummary = document.querySelector('#don-twitch-summary')
  const twitchScopesText = document.querySelector('#don-twitch-scopes')
  const twitchTopicsText = document.querySelector('#don-twitch-topics')
  const twitchUpgradeForm = document.querySelector('#don-twitch-upgrade-form')
  const twitchUpgradeScope = document.querySelector('#don-twitch-upgrade-scope')
  const twitchUpgradeBtn = document.querySelector('#don-twitch-upgrade-btn')
  const storageNote = document.querySelector('#don-storage-note')
  const baseCurrencySelect = document.querySelector('#don-base-currency')
  const baseCurrencySave = document.querySelector('#don-base-currency-save')
  const providersStatus = document.querySelector('#don-providers-status')
  const providersGrid = document.querySelector('#don-providers-grid')
  const simStatus = document.querySelector('#don-sim-status')
  const simForm = document.querySelector('#don-sim-form')
  const simType = document.querySelector('#don-sim-type')
  const simUser = document.querySelector('#don-sim-user')
  const simAmount = document.querySelector('#don-sim-amount')
  const simCurrency = document.querySelector('#don-sim-currency')
  const simMessage = document.querySelector('#don-sim-message')
  const simGiftBox = document.querySelector('#don-sim-gift')
  const simGiftName = document.querySelector('#don-sim-gift-name')
  const simGiftWrap = document.querySelector('#don-sim-gift-wrap')
  const feedStatus = document.querySelector('#don-feed-status')
  const feedRefresh = document.querySelector('#don-feed-refresh')
  const donationsList = document.querySelector('#don-recent-donations')
  const eventsList = document.querySelector('#don-recent-events')
  const countsMeta = document.querySelector('#don-counts-meta')

  if (!providersGrid) return

  const stateLabels = {
    disconnected: { text: 'Отключён', cls: '' },
    connecting: { text: 'Подключение…', cls: 'is-warn' },
    connected: { text: 'Подключён', cls: 'is-ok' },
    polling: { text: 'Опрос каждые 5 с', cls: 'is-warn' },
    error: { text: 'Ошибка', cls: 'is-err' }
  }

  const eventLabels = {
    stream_online: 'Начало эфира',
    stream_offline: 'Завершение эфира',
    follow: 'Фоллоу',
    sub: 'Подписка',
    resub: 'Продление',
    gift_sub: 'Подарочная подписка',
    raid: 'Рейд',
    bits: 'Bits',
    donation: 'Донат',
    redemption: 'Баллы канала'
  }

  const scopeLabels = {
    'moderator:read:followers': 'фоллоу',
    'channel:read:subscriptions': 'подписки',
    'bits:read': 'bits',
    'channel:read:redemptions': 'баллы канала'
  }

  let providersData = []
  let runtimeByProvider = {}
  let statusLoaded = false
  let eventsSource = null

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function makeBadge(text, cls) {
    const span = document.createElement('span')
    span.className = cls ? `don-badge ${cls}` : 'don-badge'
    span.textContent = text
    return span
  }

  function formatTime(iso) {
    if (!iso) return ''
    const d = new Date(iso)
    if (Number.isNaN(d.getTime())) return iso
    return d.toLocaleTimeString('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit' })
  }

  function formatMoney(amount, currency) {
    const n = Number(amount || 0)
    const numStr = Number.isInteger(n) ? String(n) : n.toFixed(2)
    return `${numStr} ${currency || 'RUB'}`
  }

  function renderTwitchStatus(tw) {
    if (!tw) return
    const st = stateLabels[tw.state] || stateLabels.disconnected
    const loginPart = tw.login ? ` (@${tw.login})` : ''
    twitchSummary.textContent = `События Twitch: ${st.text}${loginPart}.`
    if (tw.lastError) {
      twitchSummary.textContent += ` (${tw.lastError})`
    }

    const granted = Array.isArray(tw.grantedScopes) ? tw.grantedScopes : []
    const missing = Array.isArray(tw.missingScopes) ? tw.missingScopes : []
    const topics = Array.isArray(tw.activeTopics) ? tw.activeTopics : []

    if (missing.length === 0) {
      twitchScopesText.textContent = 'Все нужные права Twitch для событий выданы.'
      twitchUpgradeForm.hidden = true
    } else {
      const names = missing.map(s => scopeLabels[s] || s).join(', ')
      twitchScopesText.textContent = `Не выданы права для: ${names}.`
      twitchUpgradeScope.value = missing.join(' ')
      twitchUpgradeBtn.textContent = `Выдать недостающие права (${missing.length})`
      twitchUpgradeForm.hidden = !tw.login
    }

    twitchTopicsText.textContent = topics.length
      ? `Активные подписки EventSub: ${topics.join(', ')}`
      : `Подписки EventSub появятся после входа в Twitch. Выдано прав: ${granted.length}.`
  }

  function renderProviders() {
    clearEl(providersGrid)
    for (const p of providersData) {
      const rt = runtimeByProvider[p.provider] || { state: 'disconnected' }
      const badgeInfo = stateLabels[rt.state] || stateLabels.disconnected

      const card = document.createElement('div')
      card.className = 'don-provider-card'

      const head = document.createElement('div')
      head.className = 'don-card-head'
      const title = document.createElement('strong')
      title.textContent = p.label
      head.appendChild(title)
      head.appendChild(makeBadge(badgeInfo.text, badgeInfo.cls))
      card.appendChild(head)

      const enableLabel = document.createElement('label')
      enableLabel.className = 'checkbox-row'
      const enableBox = document.createElement('input')
      enableBox.type = 'checkbox'
      enableBox.checked = Boolean(p.enabled)
      const enableSpan = document.createElement('span')
      enableSpan.textContent = 'Включить приём донатов'
      enableLabel.appendChild(enableBox)
      enableLabel.appendChild(enableSpan)
      card.appendChild(enableLabel)

      const tokenField = document.createElement('label')
      tokenField.className = 'field'
      const tokenTitle = document.createElement('span')
      tokenTitle.textContent = 'API-токен'
      const tokenInput = document.createElement('input')
      tokenInput.type = 'password'
      tokenInput.autocomplete = 'new-password'
      tokenInput.spellcheck = false
      tokenInput.maxLength = 512
      tokenInput.placeholder = p.tokenConfigured ? 'Токен сохранён — введите новый для замены' : 'Вставьте токен провайдера'
      tokenField.appendChild(tokenTitle)
      tokenField.appendChild(tokenInput)
      card.appendChild(tokenField)

      const tokenRow = document.createElement('div')
      tokenRow.className = 'row'
      tokenRow.appendChild(makeBadge(p.tokenConfigured ? 'Токен сохранён' : 'Токен не задан', p.tokenConfigured ? 'is-ok' : ''))
      const clearBtn = document.createElement('button')
      clearBtn.type = 'button'
      clearBtn.className = 'button-danger'
      clearBtn.textContent = 'Удалить токен'
      clearBtn.hidden = !p.tokenConfigured
      tokenRow.appendChild(clearBtn)
      card.appendChild(tokenRow)

      const advWrap = document.createElement('div')
      advWrap.className = 'advanced-only'
      const apiField = document.createElement('label')
      apiField.className = 'field'
      const apiLabel = document.createElement('span')
      apiLabel.textContent = 'Свой API URL (необязательно)'
      const apiInput = document.createElement('input')
      apiInput.type = 'url'
      apiInput.spellcheck = false
      apiInput.maxLength = 512
      apiInput.placeholder = 'По умолчанию'
      apiInput.value = p.apiBaseUrl || ''
      apiField.appendChild(apiLabel)
      apiField.appendChild(apiInput)
      advWrap.appendChild(apiField)

      const streamField = document.createElement('label')
      streamField.className = 'field'
      const streamLabel = document.createElement('span')
      streamLabel.textContent = 'Свой WS/SSE URL (необязательно)'
      const streamInput = document.createElement('input')
      streamInput.type = 'text'
      streamInput.spellcheck = false
      streamInput.maxLength = 512
      streamInput.placeholder = 'По умолчанию'
      streamInput.value = p.streamUrl || ''
      streamField.appendChild(streamLabel)
      streamField.appendChild(streamInput)
      advWrap.appendChild(streamField)
      card.appendChild(advWrap)

      if (rt.lastError) {
        const errP = document.createElement('p')
        errP.className = 'meta'
        errP.style.margin = '0'
        errP.style.color = '#ffb3c4'
        errP.textContent = rt.lastError
        card.appendChild(errP)
      }

      const metaP = document.createElement('p')
      metaP.className = 'meta'
      metaP.style.margin = '0'
      const parts = []
      if (rt.lastEventAt) parts.push(`событие: ${formatTime(rt.lastEventAt)}`)
      if (rt.lastPollAt) parts.push(`опрос: ${formatTime(rt.lastPollAt)}`)
      metaP.textContent = parts.join(' · ')
      if (parts.length) card.appendChild(metaP)

      const actions = document.createElement('div')
      actions.className = 'row'
      const saveBtn = document.createElement('button')
      saveBtn.type = 'button'
      saveBtn.textContent = 'Сохранить'
      const importBtn = document.createElement('button')
      importBtn.type = 'button'
      importBtn.className = 'button-secondary'
      importBtn.textContent = 'Импорт истории'
      importBtn.disabled = !p.tokenConfigured
      actions.appendChild(saveBtn)
      actions.appendChild(importBtn)
      card.appendChild(actions)

      saveBtn.addEventListener('click', async () => {
        saveBtn.disabled = true
        providersStatus.textContent = `Сохраняем ${p.label}…`
        const body = {
          provider: p.provider,
          enabled: enableBox.checked,
          apiBaseUrl: apiInput.value.trim(),
          streamUrl: streamInput.value.trim()
        }
        if (tokenInput.value.trim()) {
          body.token = tokenInput.value.trim()
        }
        try {
          const resp = await fetch('/donations/providers', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(body)
          })
          if (!resp.ok) throw new Error(await resp.text())
          const data = await resp.json()
          applyProvidersResponse(data)
          providersStatus.textContent = `Настройки ${p.label} сохранены.`
        } catch (err) {
          providersStatus.textContent = `Ошибка сохранения ${p.label}: ${err.message || 'проверьте поля'}`
        } finally {
          saveBtn.disabled = false
        }
      })

      clearBtn.addEventListener('click', async () => {
        clearBtn.disabled = true
        providersStatus.textContent = `Удаляем токен ${p.label}…`
        try {
          const resp = await fetch('/donations/providers', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ provider: p.provider, clearToken: true, enabled: false })
          })
          if (!resp.ok) throw new Error(await resp.text())
          const data = await resp.json()
          applyProvidersResponse(data)
          providersStatus.textContent = `Токен ${p.label} удалён.`
        } catch {
          providersStatus.textContent = `Не удалось удалить токен ${p.label}.`
        } finally {
          clearBtn.disabled = false
        }
      })

      importBtn.addEventListener('click', async () => {
        importBtn.disabled = true
        providersStatus.textContent = `Импортируем историю ${p.label}…`
        try {
          const resp = await fetch('/donations/import', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ provider: p.provider, maxPages: 10 })
          })
          const data = await resp.json().catch(() => ({}))
          if (!resp.ok) {
            throw new Error(data.error || `HTTP ${resp.status}`)
          }
          providersStatus.textContent = `Импорт ${p.label}: найдено ${data.fetched}, добавлено ${data.inserted}, пропущено дублей ${data.skipped}.`
          await loadRecent()
          await loadStatus()
        } catch (err) {
          providersStatus.textContent = `Ошибка импорта ${p.label}: ${err.message || 'не удалось загрузить'}`
        } finally {
          importBtn.disabled = false
        }
      })

      providersGrid.appendChild(card)
    }
  }

  function applyProvidersResponse(data) {
    if (!data || typeof data !== 'object') return
    providersData = Array.isArray(data.providers) ? data.providers : []
    storageNote.hidden = Boolean(data.secretStorageReady)
    if (Array.isArray(data.supportedCurrencies)) {
      const prev = data.baseCurrency || 'RUB'
      clearEl(baseCurrencySelect)
      for (const code of data.supportedCurrencies) {
        const opt = document.createElement('option')
        opt.value = code
        opt.textContent = code
        if (code === prev) opt.selected = true
        baseCurrencySelect.appendChild(opt)
      }
    }
    renderProviders()
  }

  function applyStatus(snap) {
    if (!snap || typeof snap !== 'object') return
    statusLoaded = true
    countsMeta.textContent = `В базе: донатов — ${snap.donationCount || 0}, событий канала — ${snap.channelEventCount || 0}. Базовая валюта: ${snap.baseCurrency || 'RUB'}.`
    storageNote.hidden = Boolean(snap.secretStorageReady)
    renderTwitchStatus(snap.twitch)
    runtimeByProvider = {}
    if (Array.isArray(snap.providers)) {
      for (const p of snap.providers) {
        runtimeByProvider[p.provider] = p
      }
    }
    if (providersData.length) renderProviders()
  }

  function renderRecent(data) {
    clearEl(donationsList)
    clearEl(eventsList)

    const dons = data && Array.isArray(data.donations) ? data.donations : []
    if (!dons.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Пока нет донатов. Нажмите кнопку тестового доната выше, чтобы проверить цепочку.'
      donationsList.appendChild(li)
    } else {
      for (const d of dons) {
        const li = document.createElement('li')
        li.className = 'don-feed-item'

        const head = document.createElement('div')
        head.className = 'don-feed-head'

        const donor = document.createElement('strong')
        donor.textContent = d.donorName || 'Аноним'
        head.appendChild(donor)

        const amount = document.createElement('span')
        amount.className = 'don-amount'
        amount.textContent = formatMoney(d.amount, d.currency)
        head.appendChild(amount)

        if (d.currency && d.amountBase !== undefined && d.currency !== baseCurrencySelect.value) {
          const norm = document.createElement('span')
          norm.className = 'meta'
          norm.style.margin = '0'
          norm.textContent = `(≈ ${formatMoney(d.amountBase, baseCurrencySelect.value || 'RUB')})`
          head.appendChild(norm)
        }

        head.appendChild(makeBadge(d.provider || 'unknown', ''))
        if (d.isTest) head.appendChild(makeBadge('тест', 'is-test'))
        if (d.isGift) head.appendChild(makeBadge(d.giftName ? `подарок: ${d.giftName}` : 'подарок', 'is-gift'))

        const timeEl = document.createElement('span')
        timeEl.className = 'meta'
        timeEl.style.margin = '0 0 0 auto'
        timeEl.textContent = formatTime(d.createdAt)
        head.appendChild(timeEl)

        li.appendChild(head)

        if (d.message) {
          const msg = document.createElement('div')
          msg.textContent = d.message
          li.appendChild(msg)
        }
        donationsList.appendChild(li)
      }
    }

    const evs = data && Array.isArray(data.channelEvents) ? data.channelEvents : []
    if (!evs.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Пока нет событий канала.'
      eventsList.appendChild(li)
    } else {
      for (const ev of evs) {
        const li = document.createElement('li')
        li.className = 'don-feed-item'

        const head = document.createElement('div')
        head.className = 'don-feed-head'

        const label = document.createElement('strong')
        label.textContent = eventLabels[ev.eventType] || ev.eventType
        head.appendChild(label)

        if (ev.userName || ev.userLogin) {
          const user = document.createElement('span')
          user.textContent = ev.userName || ev.userLogin
          head.appendChild(user)
        }

        if (ev.amount) {
          head.appendChild(makeBadge(`${ev.amount}${ev.currency ? ' ' + ev.currency : ''}`, 'is-ok'))
        }
        if (ev.months > 0) {
          head.appendChild(makeBadge(`${ev.months} мес.`, ''))
        }
        if (ev.viewers > 0) {
          head.appendChild(makeBadge(`${ev.viewers} зрителей`, ''))
        }
        if (ev.isTest) head.appendChild(makeBadge('тест', 'is-test'))

        const timeEl = document.createElement('span')
        timeEl.className = 'meta'
        timeEl.style.margin = '0 0 0 auto'
        timeEl.textContent = formatTime(ev.createdAt)
        head.appendChild(timeEl)

        li.appendChild(head)

        if (ev.title || ev.message) {
          const detail = document.createElement('div')
          detail.className = 'meta'
          detail.style.margin = '0'
          detail.textContent = [ev.title, ev.message].filter(Boolean).join(' — ')
          li.appendChild(detail)
        }
        eventsList.appendChild(li)
      }
    }
  }

  async function loadProviders() {
    const resp = await fetch('/donations/providers', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    applyProvidersResponse(await resp.json())
  }

  async function loadStatus() {
    const resp = await fetch('/donations/status', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    applyStatus(await resp.json())
  }

  async function loadRecent() {
    const resp = await fetch('/donations/recent?limit=25', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    renderRecent(await resp.json())
  }

  async function refreshAll() {
    try {
      await Promise.all([loadProviders(), loadStatus(), loadRecent()])
      feedStatus.textContent = ''
    } catch {
      feedStatus.textContent = 'Не удалось загрузить данные о донатах и событиях.'
    }
  }

  baseCurrencySave.addEventListener('click', async () => {
    baseCurrencySave.disabled = true
    providersStatus.textContent = 'Сохраняем базовую валюту…'
    try {
      const resp = await fetch('/donations/providers', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ baseCurrency: baseCurrencySelect.value })
      })
      if (!resp.ok) throw new Error(await resp.text())
      applyProvidersResponse(await resp.json())
      await loadStatus()
      providersStatus.textContent = `Базовая валюта изменена на ${baseCurrencySelect.value}.`
    } catch {
      providersStatus.textContent = 'Не удалось сохранить базовую валюту.'
    } finally {
      baseCurrencySave.disabled = false
    }
  })

  async function sendTestEvent(payload, label) {
    simStatus.textContent = `Отправляем: ${label}…`
    try {
      const resp = await fetch('/donations/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      simStatus.textContent = `Отправлено (${label}) с меткой «тест» (is_test = 1).`
      await Promise.all([loadRecent(), loadStatus()])
    } catch {
      simStatus.textContent = `Не удалось отправить тестовое событие (${label}).`
    }
  }

  const presetPayloads = {
    donation: { label: 'Донат 500 ₽', body: { type: 'donation', user: 'Алиса', amount: 500, currency: 'RUB', message: 'Отличный стрим!' } },
    gift: { label: 'Подарок', body: { type: 'donation', user: 'Максим', amount: 300, currency: 'RUB', isGift: true, giftName: 'Золотой кот', message: 'Держи подарок!' } },
    follow: { label: 'Фоллоу', body: { type: 'follow', user: 'Новый зритель' } },
    sub: { label: 'Подписка', body: { type: 'sub', user: 'Сабскрайбер', months: 1, title: 'Tier 1' } },
    raid: { label: 'Рейд', body: { type: 'raid', user: 'ДругСтример', viewers: 42 } },
    bits: { label: 'Bits', body: { type: 'bits', user: 'Щедрый', amount: 250, message: 'Держи битсы!' } },
    redemption: { label: 'Баллы канала', body: { type: 'redemption', user: 'Зритель', title: 'Озвучка сообщения', message: 'Привет из баллов канала!' } }
  }

  for (const btn of document.querySelectorAll('[data-don-preset]')) {
    btn.addEventListener('click', () => {
      const preset = presetPayloads[btn.dataset.donPreset]
      if (preset) sendTestEvent(preset.body, preset.label)
    })
  }

  function syncSimGiftVisibility() {
    simGiftWrap.hidden = simType.value !== 'donation'
  }
  simType.addEventListener('change', syncSimGiftVisibility)
  syncSimGiftVisibility()

  simForm.addEventListener('submit', async event => {
    event.preventDefault()
    const payload = {
      type: simType.value,
      user: simUser.value.trim(),
      amount: Number(simAmount.value || 0),
      currency: simCurrency.value,
      message: simMessage.value
    }
    if (simType.value === 'donation' && simGiftBox.checked) {
      payload.isGift = true
      payload.giftName = simGiftName.value.trim()
    }
    await sendTestEvent(payload, eventLabels[simType.value] || simType.value)
  })

  feedRefresh.addEventListener('click', () => refreshAll())

  function connectEvents() {
    if (eventsSource) return
    eventsSource = new EventSource('/events')
    eventsSource.addEventListener('donations.status', ev => {
      try {
        applyStatus(JSON.parse(ev.data))
      } catch {
        // Ignore malformed payloads.
      }
    })
    eventsSource.addEventListener('donation', () => {
      loadRecent().catch(() => {})
      loadStatus().catch(() => {})
    })
    eventsSource.addEventListener('channel.event', () => {
      loadRecent().catch(() => {})
      loadStatus().catch(() => {})
    })
  }

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-donations') {
      connectEvents()
      refreshAll()
    }
  })

  refreshAll().then(() => {
    if (!statusLoaded) return
    connectEvents()
  })
})()
