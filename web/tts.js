(() => {
  const roleLabels = {
    everyone: 'Все',
    subscriber: 'Подписчики',
    vip: 'VIP',
    moderator: 'Модераторы',
    broadcaster: 'Стример'
  }
  const roleOrder = ['everyone', 'subscriber', 'vip', 'moderator', 'broadcaster']

  const overlayUrlInput = document.querySelector('#tts-overlay-url')
  const copyBtn = document.querySelector('#tts-copy')
  const copyStatus = document.querySelector('#tts-copy-status')
  const statusText = document.querySelector('#tts-status-text')
  const togglePauseBtn = document.querySelector('#tts-pause-toggle')
  const skipBtn = document.querySelector('#tts-skip')
  const clearBtn = document.querySelector('#tts-clear')
  const statusRefreshBtn = document.querySelector('#tts-status-refresh')
  const controlStatus = document.querySelector('#tts-control-status')
  const testText = document.querySelector('#tts-test-text')
  const testBtn = document.querySelector('#tts-test-btn')

  const form = document.querySelector('#tts-form')
  const enabledBox = document.querySelector('#tts-enabled')
  const engineSelect = document.querySelector('#tts-engine')
  const volumeInput = document.querySelector('#tts-volume')
  const volumeValue = document.querySelector('#tts-volume-value')
  const rateInput = document.querySelector('#tts-rate')
  const rateValue = document.querySelector('#tts-rate-value')
  const readAuthorBox = document.querySelector('#tts-read-author')
  const allowDemoBox = document.querySelector('#tts-allow-demo')

  const piperPanel = document.querySelector('#tts-engine-piper')
  const piperBinaryText = document.querySelector('#tts-piper-binary-text')
  const piperInstallBtn = document.querySelector('#tts-piper-install')
  const piperVoicesList = document.querySelector('#tts-piper-voices')

  const browserPanel = document.querySelector('#tts-engine-browser')
  const voskPanel = document.querySelector('#tts-engine-vosk')
  const voskModelPath = document.querySelector('#tts-vosk-model-path')
  const voskBinPath = document.querySelector('#tts-vosk-bin-path')

  const yandexPanel = document.querySelector('#tts-engine-yandex')
  const yandexVoice = document.querySelector('#tts-yandex-voice')
  const yandexKeyInput = document.querySelector('#tts-yandex-key')
  const yandexKeyStatus = document.querySelector('#tts-yandex-key-status')
  const yandexClearKeyBtn = document.querySelector('#tts-yandex-clear-key')
  const yandexFolderId = document.querySelector('#tts-yandex-folder')
  const yandexStorageNote = document.querySelector('#tts-yandex-storage-note')

  const triggerMode = document.querySelector('#tts-trigger-mode')
  const prefixWrap = document.querySelector('#tts-prefix-wrap')
  const prefixInput = document.querySelector('#tts-prefix')
  const rewardWrap = document.querySelector('#tts-reward-wrap')
  const rewardTitleInput = document.querySelector('#tts-reward-title')
  const rewardIdInput = document.querySelector('#tts-reward-id')
  const rewardScopeText = document.querySelector('#tts-reward-scope-text')
  const rewardUpgradeForm = document.querySelector('#tts-reward-upgrade-form')

  const rolesGrid = document.querySelector('#tts-roles-grid')
  const stripEmotesBox = document.querySelector('#tts-strip-emotes')
  const urlMode = document.querySelector('#tts-url-mode')
  const urlRepWrap = document.querySelector('#tts-url-rep-wrap')
  const urlRepInput = document.querySelector('#tts-url-rep')
  const minLenInput = document.querySelector('#tts-min-len')
  const maxLenInput = document.querySelector('#tts-max-len')
  const cdGlobalInput = document.querySelector('#tts-cd-global')
  const cdUserInput = document.querySelector('#tts-cd-user')
  const piperBinPath = document.querySelector('#tts-piper-bin-path')
  const saveBtn = document.querySelector('#tts-save')
  const settingsStatus = document.querySelector('#tts-settings-status')

  const bansForm = document.querySelector('#tts-bans-form')
  const banLoginInput = document.querySelector('#tts-ban-login')
  const banReasonInput = document.querySelector('#tts-ban-reason')
  const banAddBtn = document.querySelector('#tts-ban-add')
  const bansStatus = document.querySelector('#tts-bans-status')
  const bansList = document.querySelector('#tts-bans-list')

  overlayUrlInput.value = new URL('/overlay/tts', location.href).href

  let currentPaused = false
  let selectedPiperVoice = 'ru_RU-irina-medium'
  let roleCheckboxes = new Map()
  let hasRedemptionScope = false
  let hasTwitchSession = false
  const banDeleteTimers = new Map()

  function initRoles() {
    rolesGrid.replaceChildren()
    roleCheckboxes = new Map()
    for (const role of roleOrder) {
      const label = document.createElement('label')
      label.className = 'checkbox-row'
      const box = document.createElement('input')
      box.type = 'checkbox'
      box.value = role
      const span = document.createElement('span')
      span.textContent = roleLabels[role]
      label.append(box, span)
      rolesGrid.append(label)
      roleCheckboxes.set(role, box)
    }
  }
  initRoles()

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

  function updateEnginePanels() {
    const eng = engineSelect.value
    piperPanel.hidden = eng !== 'piper'
    browserPanel.hidden = eng !== 'browser'
    voskPanel.hidden = eng !== 'vosk'
    yandexPanel.hidden = eng !== 'yandex'
  }

  function updateTriggerPanels() {
    const mode = triggerMode.value
    prefixWrap.hidden = mode !== 'prefix'
    rewardWrap.hidden = mode !== 'reward'
    updateRewardScopeUI()
  }

  function updateURLRepVisibility() {
    urlRepWrap.hidden = urlMode.value !== 'replace'
  }

  function updateRewardScopeUI() {
    const showUpgrade = triggerMode.value === 'reward' && hasTwitchSession && !hasRedemptionScope
    rewardUpgradeForm.hidden = !showUpgrade
    if (triggerMode.value !== 'reward') return
    if (!hasTwitchSession) {
      rewardScopeText.textContent = 'Сначала подключите Twitch на вкладке «Оверлей и настройки».'
    } else if (hasRedemptionScope) {
      rewardScopeText.textContent = 'Право channel:read:redemptions выдано.'
    } else {
      rewardScopeText.textContent = 'Для автоматического чтения наград выдайте право channel:read:redemptions.'
    }
  }

  function updateSliderLabels() {
    volumeValue.textContent = `${volumeInput.value}%`
    rateValue.textContent = `${Number(rateInput.value).toFixed(2)}×`
  }

  volumeInput.addEventListener('input', updateSliderLabels)
  rateInput.addEventListener('input', updateSliderLabels)
  engineSelect.addEventListener('change', updateEnginePanels)
  triggerMode.addEventListener('change', updateTriggerPanels)
  urlMode.addEventListener('change', updateURLRepVisibility)

  copyBtn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(overlayUrlInput.value)
      copyStatus.textContent = 'URL аудио-оверлея скопирован.'
    } catch {
      overlayUrlInput.focus()
      overlayUrlInput.select()
      copyStatus.textContent = 'Скопируйте выделенный URL сочетанием Ctrl+C.'
    }
  })

  function renderStatus(data) {
    if (!data || typeof data !== 'object') return
    currentPaused = Boolean(data.paused)
    const parts = [data.enabled ? (currentPaused ? 'На паузе' : 'Озвучка активна') : 'Озвучка выключена']
    parts.push(`движок: ${data.engine || '—'}`)
    parts.push(`в очереди: ${Number(data.queueDepth) || 0}`)
    parts.push(`озвучено: ${Number(data.playedCount) || 0}`)
    if (data.current && data.current.text) {
      parts.push(`сейчас: ${data.current.author || '—'}`)
    }
    if (data.triggerMode === 'reward') {
      parts.push(data.rewardConnected ? 'награды Twitch: подключены' : 'награды Twitch: отключены')
    }
    if (typeof data.lastError === 'string' && data.lastError) {
      parts.push(`ошибка: ${data.lastError}`)
    }
    statusText.textContent = parts.join(' · ')
    togglePauseBtn.textContent = currentPaused ? 'Продолжить' : 'Пауза'
    togglePauseBtn.disabled = false
  }

  function applySettings(cfg) {
    if (!cfg || typeof cfg !== 'object') return
    enabledBox.checked = Boolean(cfg.enabled)
    currentPaused = Boolean(cfg.paused)
    engineSelect.value = cfg.engine || 'piper'
    triggerMode.value = cfg.triggerMode || 'prefix'
    prefixInput.value = cfg.triggerPrefix || '!tts'
    rewardTitleInput.value = cfg.rewardTitle || ''
    rewardIdInput.value = cfg.rewardId || ''
    const allowed = new Set(Array.isArray(cfg.allowedRoles) ? cfg.allowedRoles : ['everyone'])
    for (const [role, box] of roleCheckboxes.entries()) {
      box.checked = allowed.has(role)
    }
    minLenInput.value = String(cfg.minLength ?? 2)
    maxLenInput.value = String(cfg.maxLength ?? 240)
    stripEmotesBox.checked = Boolean(cfg.stripEmotes)
    urlMode.value = cfg.urlMode || 'replace'
    urlRepInput.value = cfg.urlReplacement || 'ссылка'
    cdGlobalInput.value = String(cfg.cooldownGlobal ?? 3)
    cdUserInput.value = String(cfg.cooldownUser ?? 15)
    volumeInput.value = String(Math.round((Number(cfg.volume ?? 0.85)) * 100))
    rateInput.value = String(Number(cfg.speechRate ?? 1).toFixed(2))
    readAuthorBox.checked = Boolean(cfg.readAuthor)
    allowDemoBox.checked = Boolean(cfg.allowDemo)
    selectedPiperVoice = cfg.piperVoice || 'ru_RU-irina-medium'
    piperBinPath.value = cfg.piperBinPath || ''
    voskModelPath.value = cfg.voskModelPath || ''
    voskBinPath.value = cfg.voskBinPath || ''
    if (cfg.yandexVoice) yandexVoice.value = cfg.yandexVoice
    yandexFolderId.value = cfg.yandexFolderId || ''
    yandexKeyStatus.textContent = cfg.yandexKeyConfigured ? 'Ключ сохранён' : 'Ключ не задан'
    yandexClearKeyBtn.hidden = !cfg.yandexKeyConfigured
    yandexStorageNote.hidden = Boolean(cfg.secretStorageReady)
    updateSliderLabels()
    updateEnginePanels()
    updateTriggerPanels()
    updateURLRepVisibility()
  }

  function renderVoices(data) {
    if (!data || typeof data !== 'object') return
    piperBinaryText.textContent = data.piperInstalled
      ? `Piper установлен${data.piperBinaryPath ? ` (${data.piperBinaryPath})` : ''}.`
      : 'Piper ещё не установлен — нажмите кнопку ниже для установки в один клик.'
    piperInstallBtn.textContent = data.piperInstalled ? 'Переустановить Piper' : 'Установить Piper'

    const yVoices = Array.isArray(data.yandexVoices) ? data.yandexVoices : []
    const prevY = yandexVoice.value
    if (yVoices.length > 0) {
      yandexVoice.replaceChildren()
      for (const v of yVoices) {
        const opt = document.createElement('option')
        opt.value = v.id
        opt.textContent = v.name
        yandexVoice.append(opt)
      }
      if (prevY) yandexVoice.value = prevY
    }

    const voices = Array.isArray(data.piperVoices) ? data.piperVoices : []
    piperVoicesList.replaceChildren()
    for (const v of voices) {
      const li = document.createElement('li')
      li.className = 'bot-item'

      const head = document.createElement('div')
      head.className = 'bot-item-head'

      const radioLabel = document.createElement('label')
      radioLabel.className = 'checkbox-row'
      const radio = document.createElement('input')
      radio.type = 'radio'
      radio.name = 'tts-piper-voice'
      radio.value = v.id
      radio.checked = v.id === selectedPiperVoice
      radio.addEventListener('change', () => {
        if (radio.checked) selectedPiperVoice = v.id
      })
      const nameSpan = document.createElement('span')
      nameSpan.className = 'bot-item-title'
      nameSpan.textContent = v.name
      radioLabel.append(radio, nameSpan)
      head.append(radioLabel)

      head.append(createBadge(v.sizeLabel || ''))
      head.append(createBadge(v.license || '', v.licenseNotice ? 'is-deleted' : ''))
      head.append(createBadge(v.installed ? 'скачан' : 'не скачан', v.installed ? 'is-bot' : ''))
      li.append(head)

      if (v.licenseNotice) {
        const notice = document.createElement('p')
        notice.className = 'hint tts-license-note'
        notice.textContent = v.licenseNotice
        li.append(notice)
      }

      const actions = document.createElement('div')
      actions.className = 'bot-item-actions'
      const dlBtn = document.createElement('button')
      dlBtn.type = 'button'
      dlBtn.className = 'button-secondary'
      dlBtn.textContent = v.installed ? 'Обновить модель' : 'Скачать голос'
      dlBtn.addEventListener('click', async () => {
        dlBtn.disabled = true
        settingsStatus.textContent = `Скачиваем голос ${v.name}…`
        try {
          const response = await fetch('/tts/voices/install', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ voiceId: v.id })
          })
          if (!response.ok) throw new Error(await response.text())
          settingsStatus.textContent = `Голос ${v.name} установлен.`
          await loadVoices()
        } catch {
          settingsStatus.textContent = `Не удалось скачать голос ${v.name}. Проверьте интернет и попробуйте позже.`
          dlBtn.disabled = false
        }
      })
      actions.append(dlBtn)
      li.append(actions)
      piperVoicesList.append(li)
    }
  }

  function clearBanDeleteArmed(login) {
    const entry = banDeleteTimers.get(login)
    if (!entry) return
    clearTimeout(entry.timer)
    entry.btn.classList.remove('is-confirm')
    entry.btn.textContent = 'Удалить'
    banDeleteTimers.delete(login)
  }

  function renderBans(data) {
    const bans = data && Array.isArray(data.bans) ? data.bans : []
    bansList.replaceChildren()
    if (bans.length === 0) {
      bansList.append(createEmptyItem('Список исключений пуст.'))
      return
    }
    for (const b of bans) {
      const li = document.createElement('li')
      li.className = 'theme-item'
      const meta = document.createElement('div')
      meta.className = 'theme-meta'
      const title = document.createElement('strong')
      title.textContent = '@' + b.login
      meta.append(title)
      if (b.reason) {
        const reason = document.createElement('span')
        reason.className = 'theme-slug'
        reason.textContent = b.reason
        meta.append(reason)
      }
      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'button-danger'
      delBtn.textContent = 'Удалить'
      delBtn.addEventListener('click', async () => {
        if (!banDeleteTimers.has(b.login)) {
          delBtn.classList.add('is-confirm')
          delBtn.textContent = 'Точно удалить?'
          bansStatus.textContent = `Нажмите ещё раз, чтобы разбанить @${b.login}.`
          const timer = setTimeout(() => clearBanDeleteArmed(b.login), 5000)
          banDeleteTimers.set(b.login, { timer, btn: delBtn })
          return
        }
        clearBanDeleteArmed(b.login)
        delBtn.disabled = true
        try {
          const response = await fetch(`/tts/bans/${encodeURIComponent(b.login)}`, { method: 'DELETE' })
          if (!response.ok) throw new Error(response.status)
          bansStatus.textContent = `Пользователь @${b.login} убран из исключений.`
          await loadBans()
        } catch {
          bansStatus.textContent = `Не удалось удалить @${b.login}.`
          delBtn.disabled = false
        }
      })
      li.append(meta, delBtn)
      bansList.append(li)
    }
  }

  async function loadStatus() {
    try {
      const response = await fetch('/tts/status', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      renderStatus(await response.json())
    } catch {
      statusText.textContent = 'Не удалось загрузить статус TTS.'
    }
  }

  async function loadSettings() {
    try {
      const response = await fetch('/tts/settings', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      applySettings(await response.json())
    } catch {
      settingsStatus.textContent = 'Не удалось загрузить настройки TTS.'
    }
  }

  async function loadVoices() {
    try {
      const response = await fetch('/tts/voices', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      renderVoices(await response.json())
    } catch {
      piperBinaryText.textContent = 'Не удалось загрузить список голосов Piper.'
    }
  }

  async function loadBans() {
    try {
      const response = await fetch('/tts/bans', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      renderBans(await response.json())
    } catch {
      bansStatus.textContent = 'Не удалось загрузить список исключений.'
    }
  }

  async function loadTwitchScopes() {
    try {
      const response = await fetch('/twitch/status', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      hasTwitchSession = Boolean(data.session)
      const scopes = Array.isArray(data.scopes) ? data.scopes : []
      hasRedemptionScope = hasTwitchSession && scopes.includes('channel:read:redemptions')
      updateRewardScopeUI()
    } catch {
      hasTwitchSession = false
      hasRedemptionScope = false
      updateRewardScopeUI()
    }
  }

  togglePauseBtn.addEventListener('click', async () => {
    togglePauseBtn.disabled = true
    controlStatus.textContent = ''
    try {
      const response = await fetch('/tts/pause', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ paused: !currentPaused })
      })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      renderStatus(data)
      controlStatus.textContent = data.paused ? 'Озвучка поставлена на паузу.' : 'Озвучка продолжена.'
    } catch {
      controlStatus.textContent = 'Не удалось переключить паузу TTS.'
      togglePauseBtn.disabled = false
    }
  })

  skipBtn.addEventListener('click', async () => {
    skipBtn.disabled = true
    controlStatus.textContent = ''
    try {
      const response = await fetch('/tts/skip', { method: 'POST' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      renderStatus(data.status)
      controlStatus.textContent = data.skipped ? 'Текущая фраза пропущена.' : 'Сейчас ничего не озвучивается.'
    } catch {
      controlStatus.textContent = 'Не удалось пропустить озвучку.'
    } finally {
      skipBtn.disabled = false
    }
  })

  clearBtn.addEventListener('click', async () => {
    clearBtn.disabled = true
    controlStatus.textContent = ''
    try {
      const response = await fetch('/tts/clear', { method: 'POST' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      renderStatus(data.status)
      controlStatus.textContent = `Очередь очищена (удалено: ${data.removed || 0}).`
    } catch {
      controlStatus.textContent = 'Не удалось очистить очередь.'
    } finally {
      clearBtn.disabled = false
    }
  })

  testBtn.addEventListener('click', async () => {
    testBtn.disabled = true
    controlStatus.textContent = ''
    try {
      const response = await fetch('/tts/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: testText.value.trim(), author: 'Тест' })
      })
      if (!response.ok) throw new Error(response.status)
      controlStatus.textContent = 'Тестовая фраза добавлена в очередь озвучки.'
      await loadStatus()
    } catch {
      controlStatus.textContent = 'Не удалось отправить тестовую фразу.'
    } finally {
      testBtn.disabled = false
    }
  })

  statusRefreshBtn.addEventListener('click', () => {
    controlStatus.textContent = ''
    loadStatus()
    loadVoices()
    loadTwitchScopes()
  })

  piperInstallBtn.addEventListener('click', async () => {
    piperInstallBtn.disabled = true
    settingsStatus.textContent = 'Скачиваем и устанавливаем Piper…'
    try {
      const response = await fetch('/tts/piper/install', { method: 'POST' })
      if (!response.ok) throw new Error(await response.text())
      settingsStatus.textContent = 'Piper успешно установлен.'
      await loadVoices()
      await loadStatus()
    } catch {
      settingsStatus.textContent = 'Не удалось установить Piper. Проверьте интернет или укажите путь в расширенных настройках.'
    } finally {
      piperInstallBtn.disabled = false
    }
  })

  yandexClearKeyBtn.addEventListener('click', async () => {
    yandexClearKeyBtn.disabled = true
    try {
      const response = await fetch('/tts/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ clearYandexKey: true })
      })
      if (!response.ok) throw new Error(response.status)
      applySettings(await response.json())
      yandexKeyInput.value = ''
      settingsStatus.textContent = 'API-ключ Yandex SpeechKit удалён.'
    } catch {
      settingsStatus.textContent = 'Не удалось удалить API-ключ.'
    } finally {
      yandexClearKeyBtn.disabled = false
    }
  })

  form.addEventListener('submit', async event => {
    event.preventDefault()
    const allowedRoles = []
    for (const [role, box] of roleCheckboxes.entries()) {
      if (box.checked) allowedRoles.push(role)
    }
    if (allowedRoles.length === 0) {
      settingsStatus.textContent = 'Выберите хотя бы одну роль зрителей.'
      return
    }
    saveBtn.disabled = true
    settingsStatus.textContent = ''
    const payload = {
      enabled: enabledBox.checked,
      engine: engineSelect.value,
      triggerMode: triggerMode.value,
      triggerPrefix: prefixInput.value.trim(),
      rewardTitle: rewardTitleInput.value.trim(),
      rewardId: rewardIdInput.value.trim(),
      allowedRoles,
      minLength: Number.parseInt(minLenInput.value, 10) || 2,
      maxLength: Number.parseInt(maxLenInput.value, 10) || 240,
      stripEmotes: stripEmotesBox.checked,
      urlMode: urlMode.value,
      urlReplacement: urlRepInput.value.trim(),
      cooldownGlobal: Number.parseInt(cdGlobalInput.value, 10) || 0,
      cooldownUser: Number.parseInt(cdUserInput.value, 10) || 0,
      volume: Math.min(1, Math.max(0, (Number.parseFloat(volumeInput.value) || 0) / 100)),
      speechRate: Math.min(2, Math.max(0.5, Number.parseFloat(rateInput.value) || 1)),
      readAuthor: readAuthorBox.checked,
      allowDemo: allowDemoBox.checked,
      piperVoice: selectedPiperVoice,
      piperBinPath: piperBinPath.value.trim(),
      voskModelPath: voskModelPath.value.trim(),
      voskBinPath: voskBinPath.value.trim(),
      yandexVoice: yandexVoice.value || 'alena',
      yandexFolderId: yandexFolderId.value.trim()
    }
    const rawKey = yandexKeyInput.value.trim()
    if (rawKey) {
      payload.yandexApiKey = rawKey
    }
    try {
      const response = await fetch('/tts/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!response.ok) {
        settingsStatus.textContent = 'Проверьте поля настроек TTS.'
        return
      }
      applySettings(await response.json())
      yandexKeyInput.value = ''
      settingsStatus.textContent = 'Настройки TTS сохранены.'
      await loadStatus()
      await loadVoices()
    } catch {
      settingsStatus.textContent = 'Не удалось сохранить настройки TTS.'
    } finally {
      saveBtn.disabled = false
    }
  })

  bansForm.addEventListener('submit', async event => {
    event.preventDefault()
    banAddBtn.disabled = true
    bansStatus.textContent = ''
    try {
      const response = await fetch('/tts/bans', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          login: banLoginInput.value.trim(),
          reason: banReasonInput.value.trim()
        })
      })
      if (!response.ok) {
        bansStatus.textContent = 'Проверьте логин (латиница, цифры, _ и -).'
        return
      }
      banLoginInput.value = ''
      banReasonInput.value = ''
      bansStatus.textContent = 'Пользователь добавлен в список исключений TTS.'
      await loadBans()
    } catch {
      bansStatus.textContent = 'Не удалось добавить пользователя.'
    } finally {
      banAddBtn.disabled = false
    }
  })

  function loadAll() {
    loadSettings()
    loadStatus()
    loadVoices()
    loadBans()
    loadTwitchScopes()
  }

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-tts') {
      loadAll()
    }
  })

  loadAll()
})()
