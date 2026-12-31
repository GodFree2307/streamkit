(() => {
  const previewFrame = document.querySelector('#pl-preview-frame')
  const twitchSummary = document.querySelector('#pl-twitch-summary')
  const twitchScopes = document.querySelector('#pl-twitch-scopes')
  const upgradeForm = document.querySelector('#pl-twitch-upgrade-form')
  const upgradeScopeInput = document.querySelector('#pl-twitch-upgrade-scope')

  const form = document.querySelector('#pl-form')
  const enabledBox = document.querySelector('#pl-enabled')
  const showPollsBox = document.querySelector('#pl-show-polls')
  const showPredsBox = document.querySelector('#pl-show-preds')
  const showCountsBox = document.querySelector('#pl-show-counts')
  const showPercentBox = document.querySelector('#pl-show-percent')
  const showTimerBox = document.querySelector('#pl-show-timer')
  const showPredictorsBox = document.querySelector('#pl-show-predictors')
  const autoHideInput = document.querySelector('#pl-auto-hide')
  const widthInput = document.querySelector('#pl-width')
  const themeSel = document.querySelector('#pl-theme')
  const posSel = document.querySelector('#pl-position')
  const accentInput = document.querySelector('#pl-accent')
  const textColInput = document.querySelector('#pl-text-color')
  const bgColInput = document.querySelector('#pl-bg-color')
  const bgTransparentBox = document.querySelector('#pl-bg-transparent')
  const statusEl = document.querySelector('#pl-status')

  const simTitleInput = document.querySelector('#pl-sim-title')
  const simChoicesInput = document.querySelector('#pl-sim-choices')
  const simPollBegin = document.querySelector('#pl-sim-poll-begin')
  const simPollProgress = document.querySelector('#pl-sim-poll-progress')
  const simPollEnd = document.querySelector('#pl-sim-poll-end')
  const simPredBegin = document.querySelector('#pl-sim-pred-begin')
  const simPredProgress = document.querySelector('#pl-sim-pred-progress')
  const simPredLock = document.querySelector('#pl-sim-pred-lock')
  const simPredEnd = document.querySelector('#pl-sim-pred-end')
  const simClear = document.querySelector('#pl-sim-clear')
  const simStatus = document.querySelector('#pl-sim-status')

  const addObsBtn = document.querySelector('#pl-add-obs')
  const copyUrlBtn = document.querySelector('#pl-copy-url')

  const themeForm = document.querySelector('#pl-theme-form')
  const themeFileInput = document.querySelector('#pl-theme-file')
  const themeSlugInput = document.querySelector('#pl-theme-slug')
  const themeNameInput = document.querySelector('#pl-theme-name')
  const themeList = document.querySelector('#pl-theme-list')
  const themeStatus = document.querySelector('#pl-theme-status')

  if (!form) return

  let availableThemes = []
  let savedTheme = 'classic'

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function postPreviewState(snapshot) {
    if (!previewFrame || !previewFrame.contentWindow) return
    try {
      previewFrame.contentWindow.postMessage({
        type: 'osd.sse',
        topic: 'polls.state',
        data: JSON.stringify(snapshot)
      }, location.origin)
    } catch {
      // Ignore detached frame.
    }
  }

  function renderTwitch(tw) {
    if (!tw || typeof tw !== 'object') return
    const granted = Array.isArray(tw.grantedScopes) ? tw.grantedScopes : []
    const missing = Array.isArray(tw.missingScopes) ? tw.missingScopes : []
    const topics = Array.isArray(tw.activeTopics) ? tw.activeTopics : []

    if (tw.connected) {
      twitchSummary.textContent = `EventSub подключён${tw.login ? ` (@${tw.login})` : ''}. Активных топиков: ${topics.length}.`
    } else if (tw.state === 'connecting') {
      twitchSummary.textContent = 'Подключаем EventSub опросов и ставок…'
    } else if (missing.length) {
      twitchSummary.textContent = 'Нужны дополнительные права Twitch для опросов и ставок.'
    } else {
      twitchSummary.textContent = 'Ожидается подключение Twitch.'
    }

    const parts = []
    if (granted.length) parts.push(`выданы: ${granted.join(', ')}`)
    if (missing.length) parts.push(`не хватает: ${missing.join(', ')}`)
    if (tw.lastError) parts.push(`ошибка: ${tw.lastError}`)
    twitchScopes.textContent = parts.join(' · ')

    if (missing.length) {
      upgradeScopeInput.value = missing.join(' ')
      upgradeForm.hidden = false
    } else {
      upgradeForm.hidden = true
    }
  }

  function renderThemes(selected) {
    clearEl(themeSel)
    const fallback = availableThemes.length ? availableThemes : [
      { id: 'classic', name: 'Классическая', builtIn: true },
      { id: 'compact', name: 'Компактная', builtIn: true },
      { id: 'neon', name: 'Неон', builtIn: true },
      { id: 'glass', name: 'Стекло', builtIn: true }
    ]
    for (const t of fallback) {
      const opt = document.createElement('option')
      opt.value = t.id
      opt.textContent = t.builtIn ? t.name : `${t.name} (своя)`
      themeSel.appendChild(opt)
    }
    const want = selected || savedTheme || 'classic'
    if (Array.from(themeSel.options).some(o => o.value === want)) {
      themeSel.value = want
    }

    clearEl(themeList)
    const customs = fallback.filter(t => !t.builtIn)
    if (!customs.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Пользовательские темы не загружены.'
      themeList.appendChild(li)
      return
    }
    for (const t of customs) {
      const li = document.createElement('li')
      li.className = 'row'
      li.style.justifyContent = 'space-between'
      const span = document.createElement('span')
      span.textContent = `${t.name} (${t.id})`
      const del = document.createElement('button')
      del.type = 'button'
      del.className = 'chip-btn'
      del.textContent = 'Удалить'
      del.addEventListener('click', async () => {
        try {
          const resp = await fetch(`/polls/themes/${encodeURIComponent(t.id)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(await resp.text())
          themeStatus.textContent = `Тема «${t.name}» удалена.`
          await loadAll()
        } catch (err) {
          themeStatus.textContent = `Ошибка удаления: ${err.message || ''}`
        }
      })
      li.append(span, del)
      themeList.appendChild(li)
    }
  }

  function fillForm(cfg) {
    if (!cfg) return
    savedTheme = cfg.theme || 'classic'
    enabledBox.checked = cfg.enabled !== false
    showPollsBox.checked = cfg.showPolls !== false
    showPredsBox.checked = cfg.showPredictions !== false
    showCountsBox.checked = cfg.showCounts !== false
    showPercentBox.checked = cfg.showPercent !== false
    showTimerBox.checked = cfg.showTimer !== false
    showPredictorsBox.checked = cfg.showPredictors !== false
    autoHideInput.value = String(cfg.autoHideSeconds ?? 12)
    widthInput.value = String(cfg.widthPx ?? 440)
    posSel.value = cfg.position || 'top-right'
    accentInput.value = cfg.accentColor || '#abf2d0'
    textColInput.value = cfg.textColor || '#f2eff8'
    if (cfg.bgColor === 'transparent') {
      bgTransparentBox.checked = true
      bgColInput.value = '#14131a'
    } else {
      bgTransparentBox.checked = false
      bgColInput.value = cfg.bgColor || '#14131a'
    }
    renderThemes(savedTheme)
  }

  function collectSettings() {
    return {
      enabled: enabledBox.checked,
      showPolls: showPollsBox.checked,
      showPredictions: showPredsBox.checked,
      showCounts: showCountsBox.checked,
      showPercent: showPercentBox.checked,
      showTimer: showTimerBox.checked,
      showPredictors: showPredictorsBox.checked,
      autoHideSeconds: Number(autoHideInput.value === '' ? 12 : autoHideInput.value),
      widthPx: Number(widthInput.value || 440),
      theme: themeSel.value || 'classic',
      position: posSel.value || 'top-right',
      accentColor: accentInput.value,
      textColor: textColInput.value,
      bgColor: bgTransparentBox.checked ? 'transparent' : bgColInput.value
    }
  }

  function parseChoices() {
    return simChoicesInput.value
      .split(/[\n,]/)
      .map(s => s.trim())
      .filter(Boolean)
  }

  async function runSim(payload, okMessage) {
    try {
      const resp = await fetch('/polls/simulate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const snap = await resp.json()
      postPreviewState(snap)
      simStatus.textContent = okMessage
    } catch (err) {
      simStatus.textContent = `Ошибка: ${err.message || ''}`
    }
  }

  async function loadAll() {
    try {
      const [activeResp, themesResp] = await Promise.all([
        fetch('/polls/active', { cache: 'no-store' }),
        fetch('/polls/themes', { cache: 'no-store' })
      ])
      if (themesResp.ok) {
        const td = await themesResp.json()
        availableThemes = Array.isArray(td.themes) ? td.themes : []
      }
      if (activeResp.ok) {
        const snap = await activeResp.json()
        fillForm(snap.settings)
        renderTwitch(snap.twitch)
        postPreviewState(snap)
      } else {
        renderThemes(savedTheme)
      }
    } catch {
      statusEl.textContent = 'Не удалось загрузить настройки опросов и ставок.'
    }
  }

  form.addEventListener('submit', async event => {
    event.preventDefault()
    try {
      const resp = await fetch('/polls/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(collectSettings())
      })
      if (!resp.ok) throw new Error(await resp.text())
      const data = await resp.json()
      fillForm(data.settings)
      renderTwitch(data.twitch)
      statusEl.textContent = 'Настройки опросов и ставок сохранены.'
    } catch (err) {
      statusEl.textContent = `Ошибка сохранения: ${err.message || ''}`
    }
  })

  simPollBegin.addEventListener('click', () => {
    runSim({
      action: 'begin',
      kind: 'poll',
      title: simTitleInput.value.trim(),
      choices: parseChoices()
    }, 'Тестовый опрос запущен.')
  })
  simPollProgress.addEventListener('click', () => {
    runSim({ action: 'progress', kind: 'poll' }, 'Добавлены голоса в опрос.')
  })
  simPollEnd.addEventListener('click', () => {
    runSim({ action: 'end', kind: 'poll' }, 'Опрос завершён — выбран победитель.')
  })
  simPredBegin.addEventListener('click', () => {
    runSim({
      action: 'begin',
      kind: 'prediction',
      title: simTitleInput.value.trim(),
      choices: parseChoices()
    }, 'Тестовая ставка запущена.')
  })
  simPredProgress.addEventListener('click', () => {
    runSim({ action: 'progress', kind: 'prediction' }, 'Добавлены баллы в ставку.')
  })
  simPredLock.addEventListener('click', () => {
    runSim({ action: 'lock', kind: 'prediction' }, 'Приём ставок закрыт.')
  })
  simPredEnd.addEventListener('click', () => {
    runSim({ action: 'end', kind: 'prediction' }, 'Ставка завершена — исход объявлен.')
  })
  simClear.addEventListener('click', () => {
    runSim({ action: 'clear' }, 'Оверлей очищен.')
  })

  copyUrlBtn.addEventListener('click', async () => {
    const url = `${location.origin}/overlay/polls`
    try {
      await navigator.clipboard.writeText(url)
      statusEl.textContent = 'Ссылка скопирована.'
    } catch {
      statusEl.textContent = url
    }
  })

  addObsBtn.addEventListener('click', async () => {
    try {
      const resp = await fetch('/obs/add-source', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sourceName: 'OSD — Опросы и ставки',
          url: '/overlay/polls',
          width: 1920,
          height: 1080,
          refresh: true
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      statusEl.textContent = 'Источник «OSD — Опросы и ставки» добавлен в OBS (1920×1080).'
    } catch (err) {
      statusEl.textContent = `OBS недоступен: ${err.message || ''}`
    }
  })

  themeForm.addEventListener('submit', async event => {
    event.preventDefault()
    if (!themeFileInput.files || !themeFileInput.files.length) return
    const fd = new FormData()
    fd.append('file', themeFileInput.files[0])
    if (themeSlugInput.value.trim()) fd.append('slug', themeSlugInput.value.trim())
    if (themeNameInput.value.trim()) fd.append('name', themeNameInput.value.trim())
    try {
      const resp = await fetch('/polls/themes', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const created = await resp.json()
      themeStatus.textContent = `Тема «${created.name}» загружена.`
      themeFileInput.value = ''
      themeSlugInput.value = ''
      themeNameInput.value = ''
      await loadAll()
    } catch (err) {
      themeStatus.textContent = `Ошибка загрузки: ${err.message || ''}`
    }
  })

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail || detail.topic !== 'polls.state') return
    try {
      const snap = JSON.parse(detail.data)
      renderTwitch(snap.twitch)
      postPreviewState(snap)
    } catch {
      // Ignore malformed payload.
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-polls') {
      loadAll()
    }
  })
})()
