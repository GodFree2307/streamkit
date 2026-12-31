(() => {
  const overlayUrlInput = document.querySelector('#alerts-overlay-url')
  const copyBtn = document.querySelector('#alerts-copy')
  const copyStatus = document.querySelector('#alerts-copy-status')
  const statusText = document.querySelector('#alerts-status-text')
  const pauseBtn = document.querySelector('#alerts-pause-toggle')
  const skipBtn = document.querySelector('#alerts-skip')
  const replayBtn = document.querySelector('#alerts-replay')
  const clearBtn = document.querySelector('#alerts-clear')
  const refreshBtn = document.querySelector('#alerts-refresh')
  const controlStatus = document.querySelector('#alerts-control-status')

  const globalForm = document.querySelector('#alerts-global-form')
  const globalEnabled = document.querySelector('#alerts-enabled')
  const globalMinAmount = document.querySelector('#alerts-min-donation')
  const globalDurationSec = document.querySelector('#alerts-default-duration')
  const globalStatus = document.querySelector('#alerts-global-status')

  const filterEvent = document.querySelector('#alerts-filter-event')
  const rulesList = document.querySelector('#alerts-rules-list')
  const ruleForm = document.querySelector('#alerts-rule-form')
  const ruleFormTitle = document.querySelector('#alerts-rule-form-title')
  const ruleIdInput = document.querySelector('#alerts-rule-id')
  const ruleNameInput = document.querySelector('#alerts-rule-name')
  const ruleEventSelect = document.querySelector('#alerts-rule-event')
  const ruleEnabledBox = document.querySelector('#alerts-rule-enabled')
  const ruleMinInput = document.querySelector('#alerts-rule-min')
  const ruleExactInput = document.querySelector('#alerts-rule-exact')
  const ruleUserInput = document.querySelector('#alerts-rule-user')
  const ruleTierInput = document.querySelector('#alerts-rule-tier')
  const rulePriorityInput = document.querySelector('#alerts-rule-priority')
  const ruleDurationInput = document.querySelector('#alerts-rule-duration')
  const ruleMediaSelect = document.querySelector('#alerts-rule-media')
  const ruleSoundSelect = document.querySelector('#alerts-rule-sound')
  const ruleVolumeInput = document.querySelector('#alerts-rule-volume')
  const ruleVolumeVal = document.querySelector('#alerts-rule-volume-val')
  const ruleMediaSizeInput = document.querySelector('#alerts-rule-media-size')
  const ruleMediaSizeVal = document.querySelector('#alerts-rule-media-size-val')
  const ruleTextSizeInput = document.querySelector('#alerts-rule-text-size')
  const ruleTextSizeVal = document.querySelector('#alerts-rule-text-size-val')
  const ruleFontSelect = document.querySelector('#alerts-rule-font')
  const ruleTextColor = document.querySelector('#alerts-rule-text-color')
  const ruleAccentColor = document.querySelector('#alerts-rule-accent-color')
  const ruleBgColor = document.querySelector('#alerts-rule-bg-color')
  const ruleBgTransparent = document.querySelector('#alerts-rule-bg-transparent')
  const ruleEnterAnim = document.querySelector('#alerts-rule-enter')
  const ruleExitAnim = document.querySelector('#alerts-rule-exit')
  const ruleTemplateInput = document.querySelector('#alerts-rule-template')
  const ruleTtsEngine = document.querySelector('#alerts-rule-tts')
  const ruleTtsMin = document.querySelector('#alerts-rule-tts-min')
  const ruleGiftHidePhoto = document.querySelector('#alerts-rule-gift-hide-photo')
  const ruleGiftHidePrice = document.querySelector('#alerts-rule-gift-hide-price')
  const ruleGiftReadName = document.querySelector('#alerts-rule-gift-read-name')
  const ruleCancelBtn = document.querySelector('#alerts-rule-cancel')
  const ruleStatus = document.querySelector('#alerts-rule-status')

  const testCustomForm = document.querySelector('#alerts-test-custom-form')
  const testCustomUser = document.querySelector('#alerts-test-user')
  const testCustomAmount = document.querySelector('#alerts-test-amount')
  const testCustomMsg = document.querySelector('#alerts-test-message')

  const mediaForm = document.querySelector('#alerts-media-form')
  const mediaFileInput = document.querySelector('#alerts-media-file')
  const mediaStatus = document.querySelector('#alerts-media-status')
  const mediaList = document.querySelector('#alerts-media-list')

  const importForm = document.querySelector('#alerts-import-form')
  const importSource = document.querySelector('#alerts-import-source')
  const importJson = document.querySelector('#alerts-import-json')
  const importReplace = document.querySelector('#alerts-import-replace')
  const importStatus = document.querySelector('#alerts-import-status')

  if (!rulesList) return

  overlayUrlInput.value = new URL('/overlay/donate/alerts', location.href).href

  const eventLabels = {
    donation: 'Донат',
    gift: 'Подарок',
    follow: 'Фоллоу',
    sub: 'Подписка',
    resub: 'Продление',
    gift_sub: 'Подарочные подписки',
    raid: 'Рейд',
    bits: 'Bits',
    redemption: 'Баллы канала'
  }

  const ttsLabels = {
    off: 'Без TTS',
    provider: 'Движок TTS по умолчанию',
    piper: 'Piper',
    vosk: 'Vosk',
    yandex: 'Yandex',
    browser: 'Браузер'
  }

  const hexColorRE = /^#[0-9a-fA-F]{6}$/
  let rulesData = []
  let mediaFiles = []
  let paused = false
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

  function syncSliderLabels() {
    ruleVolumeVal.textContent = `${ruleVolumeInput.value}%`
    ruleMediaSizeVal.textContent = `${ruleMediaSizeInput.value} px`
    ruleTextSizeVal.textContent = `${ruleTextSizeInput.value} px`
  }

  for (const el of [ruleVolumeInput, ruleMediaSizeInput, ruleTextSizeInput]) {
    el.addEventListener('input', syncSliderLabels)
  }
  syncSliderLabels()

  copyBtn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(overlayUrlInput.value)
      copyStatus.textContent = 'URL оверлея оповещений скопирован.'
    } catch {
      overlayUrlInput.focus()
      overlayUrlInput.select()
      copyStatus.textContent = 'Скопируйте выделенный URL сочетанием Ctrl+C.'
    }
  })

  function applyStatus(st) {
    if (!st || typeof st !== 'object') return
    paused = Boolean(st.paused)
    pauseBtn.disabled = false
    pauseBtn.textContent = paused ? 'Продолжить очередь' : 'Пауза'
    replayBtn.disabled = !st.hasReplay

    const cur = st.current
      ? `Сейчас: «${st.current.ruleName || st.current.eventType}» (${st.current.user || '—'})`
      : 'Сейчас: ожидание'
    const state = st.enabled ? (paused ? 'на паузе' : 'активна') : 'выключена'
    const parts = [
      `Очередь оповещений: ${state}.`,
      cur,
      `В очереди: ${st.queueDepth || 0}.`,
      `Показано: ${st.playedCount || 0}, пропущено: ${st.skippedCount || 0}.`
    ]
    if (st.lastError) parts.push(`(${st.lastError})`)
    statusText.textContent = parts.join(' ')
  }

  function populateMediaSelects() {
    const prevMedia = ruleMediaSelect.value
    const prevSound = ruleSoundSelect.value
    clearEl(ruleMediaSelect)
    clearEl(ruleSoundSelect)

    const emptyMedia = document.createElement('option')
    emptyMedia.value = ''
    emptyMedia.textContent = 'Без медиа'
    ruleMediaSelect.appendChild(emptyMedia)

    const emptySound = document.createElement('option')
    emptySound.value = ''
    emptySound.textContent = 'Без звука'
    ruleSoundSelect.appendChild(emptySound)

    for (const f of mediaFiles) {
      if (f.kind === 'image' || f.kind === 'video') {
        const opt = document.createElement('option')
        opt.value = f.url
        opt.textContent = `${f.name} (${f.kind})`
        if (f.url === prevMedia) opt.selected = true
        ruleMediaSelect.appendChild(opt)
      } else if (f.kind === 'audio') {
        const opt = document.createElement('option')
        opt.value = f.url
        opt.textContent = f.name
        if (f.url === prevSound) opt.selected = true
        ruleSoundSelect.appendChild(opt)
      }
    }
  }

  function renderMediaList() {
    clearEl(mediaList)
    if (!mediaFiles.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Загруженных файлов пока нет. Поддерживаются PNG, JPG, GIF, WebP, WebM, MP4, MP3, WAV, OGG (до 15 МБ).'
      mediaList.appendChild(li)
      return
    }
    for (const f of mediaFiles) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const row = document.createElement('div')
      row.className = 'row'
      row.style.justifyContent = 'space-between'
      const info = document.createElement('span')
      const kb = Math.max(1, Math.round((Number(f.sizeBytes) || 0) / 1024))
      info.textContent = `${f.name} · ${f.kind} · ${kb} КБ`
      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'button-danger'
      delBtn.textContent = 'Удалить'
      delBtn.addEventListener('click', async () => {
        delBtn.disabled = true
        try {
          const resp = await fetch(`/alerts/media/${encodeURIComponent(f.name)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(resp.status)
          mediaStatus.textContent = `Файл ${f.name} удалён.`
          await loadMedia()
        } catch {
          mediaStatus.textContent = `Не удалось удалить ${f.name}.`
          delBtn.disabled = false
        }
      })
      row.append(info, delBtn)
      li.appendChild(row)
      mediaList.appendChild(li)
    }
  }

  function resetRuleForm() {
    ruleFormTitle.textContent = 'Новое правило оповещения'
    ruleIdInput.value = ''
    ruleNameInput.value = ''
    ruleEventSelect.value = 'donation'
    ruleEnabledBox.checked = true
    ruleMinInput.value = '0'
    ruleExactInput.value = '0'
    ruleUserInput.value = ''
    ruleTierInput.value = ''
    rulePriorityInput.value = '0'
    ruleDurationInput.value = '6'
    ruleMediaSelect.value = ''
    ruleSoundSelect.value = ''
    ruleVolumeInput.value = '80'
    ruleMediaSizeInput.value = '280'
    ruleTextSizeInput.value = '36'
    ruleFontSelect.value = 'Segoe UI'
    ruleTextColor.value = '#f2eff8'
    ruleAccentColor.value = '#abf2d0'
    ruleBgColor.value = '#14131a'
    ruleBgTransparent.checked = false
    ruleEnterAnim.value = 'fade_up'
    ruleExitAnim.value = 'fade_down'
    ruleTemplateInput.value = '{user} задонатил {amount} {currency}'
    ruleTtsEngine.value = 'off'
    ruleTtsMin.value = '0'
    ruleGiftHidePhoto.checked = false
    ruleGiftHidePrice.checked = false
    ruleGiftReadName.checked = true
    ruleCancelBtn.hidden = true
    syncSliderLabels()
  }

  function editRule(r) {
    ruleFormTitle.textContent = `Редактирование: ${r.name}`
    ruleIdInput.value = r.id
    ruleNameInput.value = r.name || ''
    ruleEventSelect.value = r.eventType || 'donation'
    ruleEnabledBox.checked = Boolean(r.enabled)
    ruleMinInput.value = String(r.minAmount || 0)
    ruleExactInput.value = String(r.exactAmount || 0)
    ruleUserInput.value = r.matchUser || ''
    ruleTierInput.value = r.matchTier || ''
    rulePriorityInput.value = String(r.priority || 0)
    ruleDurationInput.value = String(Math.round((Number(r.durationMs) || 6000) / 1000))
    ruleMediaSelect.value = r.mediaUrl || ''
    ruleSoundSelect.value = r.soundUrl || ''
    ruleVolumeInput.value = String(Math.round((Number(r.volume) ?? 0.8) * 100))
    ruleMediaSizeInput.value = String(r.mediaSize || 280)
    ruleTextSizeInput.value = String(r.textSize || 36)
    ruleFontSelect.value = r.fontFamily || 'Segoe UI'
    ruleTextColor.value = hexColorRE.test(r.textColor || '') ? r.textColor : '#f2eff8'
    ruleAccentColor.value = hexColorRE.test(r.accentColor || '') ? r.accentColor : '#abf2d0'
    ruleBgTransparent.checked = r.bgColor === 'transparent'
    ruleBgColor.value = hexColorRE.test(r.bgColor || '') ? r.bgColor : '#14131a'
    ruleEnterAnim.value = r.enterAnim || 'fade_up'
    ruleExitAnim.value = r.exitAnim || 'fade_down'
    ruleTemplateInput.value = r.textTemplate || ''
    ruleTtsEngine.value = r.ttsEngine || 'off'
    ruleTtsMin.value = String(r.ttsMinAmount || 0)
    ruleGiftHidePhoto.checked = Boolean(r.giftHidePhoto)
    ruleGiftHidePrice.checked = Boolean(r.giftHidePrice)
    ruleGiftReadName.checked = Boolean(r.giftReadItemName)
    ruleCancelBtn.hidden = false
    syncSliderLabels()
    ruleForm.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  function renderRules() {
    clearEl(rulesList)
    const f = filterEvent.value
    const visible = f ? rulesData.filter(r => r.eventType === f) : rulesData
    if (!visible.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Нет правил для выбранного фильтра.'
      rulesList.appendChild(li)
      return
    }
    for (const r of visible) {
      const li = document.createElement('li')
      li.className = r.enabled ? 'alerts-rule-card' : 'alerts-rule-card is-disabled'

      const head = document.createElement('div')
      head.className = 'don-feed-head'

      const swatch = document.createElement('span')
      swatch.className = 'alerts-swatch'
      if (hexColorRE.test(r.accentColor || '')) {
        swatch.style.background = r.accentColor
      }
      head.appendChild(swatch)

      const name = document.createElement('strong')
      name.textContent = r.name
      head.appendChild(name)

      head.appendChild(makeBadge(eventLabels[r.eventType] || r.eventType, 'is-ok'))
      if (!r.enabled) head.appendChild(makeBadge('выкл', ''))
      if (r.minAmount > 0) head.appendChild(makeBadge(`от ${r.minAmount}`, 'is-warn'))
      if (r.exactAmount > 0) head.appendChild(makeBadge(`ровно ${r.exactAmount}`, 'is-test'))
      if (r.matchTier) head.appendChild(makeBadge(r.matchTier, 'is-gift'))
      if (r.matchUser) head.appendChild(makeBadge(`@${r.matchUser}`, 'is-test'))
      if (r.ttsEngine && r.ttsEngine !== 'off') head.appendChild(makeBadge(`TTS: ${ttsLabels[r.ttsEngine] || r.ttsEngine}`, ''))

      const tpl = document.createElement('p')
      tpl.className = 'meta'
      tpl.style.margin = '0'
      tpl.textContent = `${r.textTemplate} · ${Math.round((r.durationMs || 6000) / 1000)} с · медиа ${r.mediaSize || 280} px · текст ${r.textSize || 36} px`

      const actions = document.createElement('div')
      actions.className = 'bot-item-actions'

      const testBtn = document.createElement('button')
      testBtn.type = 'button'
      testBtn.className = 'button-secondary'
      testBtn.textContent = 'Тест правила'
      testBtn.addEventListener('click', () => triggerTest({ ruleId: r.id, eventType: r.eventType }, `правило «${r.name}»`))

      const editBtn = document.createElement('button')
      editBtn.type = 'button'
      editBtn.className = 'button-secondary'
      editBtn.textContent = 'Изменить'
      editBtn.addEventListener('click', () => editRule(r))

      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'button-danger'
      delBtn.textContent = 'Удалить'
      delBtn.addEventListener('click', async () => {
        delBtn.disabled = true
        try {
          const resp = await fetch(`/alerts/rules/${encodeURIComponent(r.id)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(resp.status)
          ruleStatus.textContent = `Правило «${r.name}» удалено.`
          await loadRules()
        } catch {
          ruleStatus.textContent = `Не удалось удалить правило «${r.name}».`
          delBtn.disabled = false
        }
      })

      actions.append(testBtn, editBtn, delBtn)
      li.append(head, tpl, actions)
      rulesList.appendChild(li)
    }
  }

  async function loadRules() {
    const resp = await fetch('/alerts/rules', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    if (data.settings) {
      globalEnabled.checked = Boolean(data.settings.enabled)
      globalMinAmount.value = String(data.settings.minDonationAmount || 0)
      globalDurationSec.value = String(Math.round((Number(data.settings.defaultDurationMs) || 6000) / 1000))
    }
    rulesData = Array.isArray(data.rules) ? data.rules : []
    renderRules()
  }

  async function loadStatus() {
    const resp = await fetch('/alerts/status', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    applyStatus(await resp.json())
  }

  async function loadMedia() {
    const resp = await fetch('/alerts/media', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    mediaFiles = Array.isArray(data.files) ? data.files : []
    populateMediaSelects()
    renderMediaList()
  }

  async function refreshAll() {
    try {
      await Promise.all([loadRules(), loadStatus(), loadMedia()])
    } catch {
      controlStatus.textContent = 'Не удалось загрузить настройки оповещений.'
    }
  }

  async function triggerTest(payload, label) {
    controlStatus.textContent = `Отправляем тест: ${label}…`
    try {
      const resp = await fetch('/alerts/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const play = await resp.json()
      controlStatus.textContent = `Тест «${label}» добавлен в очередь (сработало правило «${play.ruleName}»). В базу донатов не записан.`
      await loadStatus()
    } catch (err) {
      controlStatus.textContent = `Ошибка теста (${label}): ${err.message || 'не удалось отправить'}`
    }
  }

  const testPresets = {
    'don-150': { label: 'Донат 150 ₽', body: { eventType: 'donation', user: 'Алиса', amount: 150, currency: 'RUB', message: 'На кофе!' } },
    'don-600': { label: 'Донат 600 ₽', body: { eventType: 'donation', user: 'Борис', amount: 600, currency: 'RUB', message: 'Крупный тест!' } },
    'don-1500': { label: 'Донат 1500 ₽', body: { eventType: 'donation', user: 'Легенда', amount: 1500, currency: 'RUB', message: 'Эпический тест!' } },
    gift: { label: 'Подарок', body: { eventType: 'gift', user: 'Максим', amount: 300, currency: 'RUB', isGift: true, giftName: 'Золотой кот', giftPrice: 300, message: 'Держи подарок!' } },
    follow: { label: 'Фоллоу', body: { eventType: 'follow', user: 'Новый зритель' } },
    'sub-prime': { label: 'Подписка Prime', body: { eventType: 'sub', user: 'Праймер', title: 'Prime', months: 1 } },
    raid: { label: 'Рейд', body: { eventType: 'raid', user: 'ДругСтример', viewers: 42 } },
    bits: { label: 'Bits', body: { eventType: 'bits', user: 'Щедрый', amount: 250, currency: 'BITS', message: 'Держи битсы!' } }
  }

  for (const btn of document.querySelectorAll('[data-alert-preset]')) {
    btn.addEventListener('click', () => {
      const preset = testPresets[btn.dataset.alertPreset]
      if (preset) triggerTest(preset.body, preset.label)
    })
  }

  if (testCustomForm) {
    testCustomForm.addEventListener('submit', event => {
      event.preventDefault()
      triggerTest({
        eventType: 'donation',
        user: testCustomUser.value,
        amount: Number(testCustomAmount.value || 150),
        currency: 'RUB',
        message: testCustomMsg.value
      }, 'своё тестовое оповещение')
    })
  }

  pauseBtn.addEventListener('click', async () => {
    pauseBtn.disabled = true
    try {
      const resp = await fetch('/alerts/queue/pause', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ paused: !paused })
      })
      if (!resp.ok) throw new Error(resp.status)
      applyStatus(await resp.json())
    } catch {
      controlStatus.textContent = 'Не удалось переключить паузу.'
      pauseBtn.disabled = false
    }
  })

  skipBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/alerts/queue/skip', { method: 'POST' })
      if (!resp.ok) throw new Error(resp.status)
      const data = await resp.json()
      applyStatus(data.status)
      controlStatus.textContent = data.skipped ? 'Текущее оповещение пропущено.' : 'Сейчас ничего не проигрывается.'
    } catch {
      controlStatus.textContent = 'Не удалось пропустить оповещение.'
    }
  })

  replayBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/alerts/queue/replay', { method: 'POST' })
      if (!resp.ok) throw new Error(resp.status)
      controlStatus.textContent = 'Последнее оповещение поставлено на повтор.'
      await loadStatus()
    } catch {
      controlStatus.textContent = 'Пока нечего повторять.'
    }
  })

  clearBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/alerts/queue/clear', { method: 'POST' })
      if (!resp.ok) throw new Error(resp.status)
      applyStatus(await resp.json())
      controlStatus.textContent = 'Очередь оповещений очищена.'
    } catch {
      controlStatus.textContent = 'Не удалось очистить очередь.'
    }
  })

  refreshBtn.addEventListener('click', () => refreshAll())
  filterEvent.addEventListener('change', renderRules)
  ruleCancelBtn.addEventListener('click', resetRuleForm)

  globalForm.addEventListener('submit', async event => {
    event.preventDefault()
    try {
      const resp = await fetch('/alerts/rules', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          settings: {
            enabled: globalEnabled.checked,
            minDonationAmount: Number(globalMinAmount.value || 0),
            defaultDurationMs: Math.round(Number(globalDurationSec.value || 6) * 1000)
          }
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      globalStatus.textContent = 'Общие настройки оповещений сохранены.'
      await loadStatus()
    } catch {
      globalStatus.textContent = 'Не удалось сохранить общие настройки.'
    }
  })

  for (const chip of document.querySelectorAll('[data-alert-var]')) {
    chip.addEventListener('click', () => {
      const token = chip.dataset.alertVar
      const start = ruleTemplateInput.selectionStart ?? ruleTemplateInput.value.length
      const end = ruleTemplateInput.selectionEnd ?? ruleTemplateInput.value.length
      const cur = ruleTemplateInput.value
      ruleTemplateInput.value = cur.slice(0, start) + token + cur.slice(end)
      ruleTemplateInput.focus()
      ruleTemplateInput.selectionStart = ruleTemplateInput.selectionEnd = start + token.length
    })
  }

  ruleForm.addEventListener('submit', async event => {
    event.preventDefault()
    const id = ruleIdInput.value.trim()
    const body = {
      id,
      name: ruleNameInput.value.trim(),
      eventType: ruleEventSelect.value,
      enabled: ruleEnabledBox.checked,
      priority: Number(rulePriorityInput.value || 0),
      minAmount: Number(ruleMinInput.value || 0),
      exactAmount: Number(ruleExactInput.value || 0),
      matchUser: ruleUserInput.value.trim(),
      matchTier: ruleTierInput.value.trim(),
      durationMs: Math.round(Number(ruleDurationInput.value || 6) * 1000),
      mediaUrl: ruleMediaSelect.value,
      soundUrl: ruleSoundSelect.value,
      volume: Number(ruleVolumeInput.value || 80) / 100,
      mediaSize: Number(ruleMediaSizeInput.value || 280),
      textSize: Number(ruleTextSizeInput.value || 36),
      fontFamily: ruleFontSelect.value,
      textColor: ruleTextColor.value,
      accentColor: ruleAccentColor.value,
      bgColor: ruleBgTransparent.checked ? 'transparent' : ruleBgColor.value,
      enterAnim: ruleEnterAnim.value,
      exitAnim: ruleExitAnim.value,
      textTemplate: ruleTemplateInput.value,
      ttsEngine: ruleTtsEngine.value,
      ttsMinAmount: Number(ruleTtsMin.value || 0),
      giftHidePhoto: ruleGiftHidePhoto.checked,
      giftHidePrice: ruleGiftHidePrice.checked,
      giftReadItemName: ruleGiftReadName.checked
    }
    const endpoint = id ? `/alerts/rules/${encodeURIComponent(id)}` : '/alerts/rules'
    const method = id ? 'PUT' : 'POST'
    try {
      const resp = await fetch(endpoint, {
        method,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      })
      if (!resp.ok) throw new Error(await resp.text())
      ruleStatus.textContent = id ? 'Правило обновлено.' : 'Новое правило создано.'
      resetRuleForm()
      await loadRules()
    } catch (err) {
      ruleStatus.textContent = `Не удалось сохранить правило: ${err.message || 'проверьте поля'}`
    }
  })

  mediaForm.addEventListener('submit', async event => {
    event.preventDefault()
    const file = mediaFileInput.files && mediaFileInput.files[0]
    if (!file) {
      mediaStatus.textContent = 'Выберите файл для загрузки.'
      return
    }
    const fd = new FormData()
    fd.append('file', file)
    mediaStatus.textContent = 'Загружаем файл…'
    try {
      const resp = await fetch('/alerts/media', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      mediaStatus.textContent = `Загружено: ${saved.name}.`
      mediaFileInput.value = ''
      await loadMedia()
    } catch (err) {
      mediaStatus.textContent = `Ошибка загрузки: ${err.message || 'недопустимый файл'}`
    }
  })

  importForm.addEventListener('submit', async event => {
    event.preventDefault()
    importStatus.textContent = 'Импортируем правила…'
    try {
      const resp = await fetch('/alerts/import', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          source: importSource.value,
          payload: importJson.value,
          replace: importReplace.checked
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const res = await resp.json()
      importStatus.textContent = `Импортировано правил: ${res.imported} (формат: ${res.source}). Внешние ссылки на медиа очищены.`
      importJson.value = ''
      await loadRules()
    } catch (err) {
      importStatus.textContent = `Ошибка импорта: ${err.message || 'проверьте JSON'}`
    }
  })

  function connectEvents() {
    if (eventsSource) return
    eventsSource = new EventSource('/events')
    eventsSource.addEventListener('alert.status', ev => {
      try {
        applyStatus(JSON.parse(ev.data))
      } catch {
        // Ignore malformed payloads.
      }
    })
  }

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-alerts') {
      connectEvents()
      refreshAll()
    }
  })
})()
