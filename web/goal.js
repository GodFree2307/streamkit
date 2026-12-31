(() => {
  const overlayUrlInput = document.querySelector('#goal-overlay-url')
  const copyBtn = document.querySelector('#goal-copy')
  const copyStatus = document.querySelector('#goal-copy-status')
  const summaryText = document.querySelector('#goal-summary-text')
  const syncBadge = document.querySelector('#goal-sync-badge')
  const test500Btn = document.querySelector('#goal-test-500')
  const test2000Btn = document.querySelector('#goal-test-2000')
  const testResetBtn = document.querySelector('#goal-test-reset')
  const testStatus = document.querySelector('#goal-test-status')

  const form = document.querySelector('#goal-form')
  const titleInput = document.querySelector('#goal-title')
  const targetInput = document.querySelector('#goal-target')
  const offsetInput = document.querySelector('#goal-offset')
  const currencySelect = document.querySelector('#goal-currency')
  const formatSelect = document.querySelector('#goal-format')
  const includeGiftsBox = document.querySelector('#goal-include-gifts')
  const showPercentBox = document.querySelector('#goal-show-percent')
  const showRemainingBox = document.querySelector('#goal-show-remaining')
  const sinceInput = document.querySelector('#goal-since')
  const sinceNowBtn = document.querySelector('#goal-since-now')
  const sourceSelect = document.querySelector('#goal-source')
  const externalWrap = document.querySelector('#goal-external-wrap')
  const extProviderSelect = document.querySelector('#goal-ext-provider')
  const extUrlInput = document.querySelector('#goal-ext-url')
  const themeSelect = document.querySelector('#goal-theme')
  const barColorInput = document.querySelector('#goal-bar-color')
  const trackColorInput = document.querySelector('#goal-track-color')
  const textColorInput = document.querySelector('#goal-text-color')
  const bgColorInput = document.querySelector('#goal-bg-color')
  const bgTransparentBox = document.querySelector('#goal-bg-transparent')
  const saveStatus = document.querySelector('#goal-save-status')

  const zipForm = document.querySelector('#goal-theme-zip-form')
  const zipFileInput = document.querySelector('#goal-theme-zip-file')
  const zipSlugInput = document.querySelector('#goal-theme-zip-slug')
  const zipNameInput = document.querySelector('#goal-theme-zip-name')
  const folderForm = document.querySelector('#goal-theme-folder-form')
  const folderPathInput = document.querySelector('#goal-theme-folder-path')
  const folderSlugInput = document.querySelector('#goal-theme-folder-slug')
  const themeStatus = document.querySelector('#goal-theme-status')
  const themeList = document.querySelector('#goal-theme-list')

  if (!form) return

  overlayUrlInput.value = new URL('/overlay/goal', location.href).href

  const hexColorRE = /^#[0-9a-fA-F]{6}$/
  let currentTheme = 'classic'

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function syncSourceVisibility() {
    externalWrap.hidden = sourceSelect.value !== 'external'
  }
  sourceSelect.addEventListener('change', syncSourceVisibility)
  syncSourceVisibility()

  copyBtn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(overlayUrlInput.value)
      copyStatus.textContent = 'URL оверлея сбора скопирован.'
    } catch {
      overlayUrlInput.focus()
      overlayUrlInput.select()
      copyStatus.textContent = 'Скопируйте выделенный URL сочетанием Ctrl+C.'
    }
  })

  function applyState(state) {
    if (!state || typeof state !== 'object') return
    const cfg = state.settings || {}
    currentTheme = cfg.theme || 'classic'

    const parts = [
      `${state.formattedCurrent || '0'} / ${state.formattedTarget || '0'} (${Math.round(Number(state.percent) || 0)}%)`
    ]
    if (Number(state.testDelta)) {
      parts.push(`тестовая дельта: ${state.testDelta > 0 ? '+' : ''}${state.testDelta}`)
    }
    summaryText.textContent = `Текущий прогресс: ${parts.join(' · ')}.`

    if (cfg.sourceMode === 'external') {
      syncBadge.hidden = false
      if (state.syncState === 'ok') {
        syncBadge.className = 'don-badge is-ok'
        syncBadge.textContent = `Внешний виджет синхронизирован (${state.externalAmount || 0})`
      } else if (state.syncState === 'error') {
        syncBadge.className = 'don-badge is-err'
        syncBadge.textContent = `Ошибка синхронизации: ${state.syncError || 'сеть'}`
      } else {
        syncBadge.className = 'don-badge is-warn'
        syncBadge.textContent = 'Синхронизация…'
      }
    } else {
      syncBadge.hidden = false
      syncBadge.className = 'don-badge is-ok'
      syncBadge.textContent = `Локальная база: ${state.ledgerAmount || 0}`
    }

    titleInput.value = cfg.title || ''
    targetInput.value = String(cfg.targetAmount || 10000)
    offsetInput.value = String(cfg.startOffset || 0)
    currencySelect.value = cfg.currency || 'RUB'
    formatSelect.value = cfg.currencyFormat || 'symbol'
    includeGiftsBox.checked = cfg.includeGifts !== false
    showPercentBox.checked = cfg.showPercent !== false
    showRemainingBox.checked = Boolean(cfg.showRemaining)
    sinceInput.value = cfg.sinceTimestamp || ''
    sourceSelect.value = cfg.sourceMode || 'ledger'
    extProviderSelect.value = cfg.externalProvider || 'donationalerts'
    extUrlInput.value = cfg.externalUrl || ''
    barColorInput.value = hexColorRE.test(cfg.barColor || '') ? cfg.barColor : '#abf2d0'
    trackColorInput.value = hexColorRE.test(cfg.trackColor || '') ? cfg.trackColor : '#24222c'
    textColorInput.value = hexColorRE.test(cfg.textColor || '') ? cfg.textColor : '#f2eff8'
    bgTransparentBox.checked = cfg.bgColor === 'transparent'
    bgColorInput.value = hexColorRE.test(cfg.bgColor || '') ? cfg.bgColor : '#14131a'
    if (Array.from(themeSelect.options).some(o => o.value === currentTheme)) {
      themeSelect.value = currentTheme
    }
    syncSourceVisibility()
    const frame = document.querySelector('.goal-preview-frame')
    if (frame && frame.contentWindow) {
      try {
        frame.contentWindow.postMessage({ type: 'osd.sse', topic: 'goal.updated', data: JSON.stringify(state) }, location.origin)
      } catch {
        // Ignore detached frames.
      }
    }
  }

  function renderThemes(themes) {
    clearEl(themeSelect)
    clearEl(themeList)
    for (const t of themes) {
      const opt = document.createElement('option')
      opt.value = t.id
      opt.textContent = t.builtIn ? t.name : `${t.name} (своя)`
      if (t.id === currentTheme) opt.selected = true
      themeSelect.appendChild(opt)
    }
    const customs = themes.filter(t => !t.builtIn)
    if (!customs.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Своих тем сбора пока нет.'
      themeList.appendChild(li)
      return
    }
    for (const t of customs) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const row = document.createElement('div')
      row.className = 'row'
      row.style.justifyContent = 'space-between'
      const label = document.createElement('span')
      label.textContent = `${t.name} (${t.id})`
      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'button-danger'
      delBtn.textContent = 'Удалить'
      delBtn.addEventListener('click', async () => {
        delBtn.disabled = true
        try {
          const resp = await fetch(`/goal/themes/${encodeURIComponent(t.id)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(resp.status)
          themeStatus.textContent = `Тема «${t.name}» удалена.`
          await Promise.all([loadThemes(), loadState()])
        } catch {
          themeStatus.textContent = `Не удалось удалить тему «${t.name}».`
          delBtn.disabled = false
        }
      })
      row.append(label, delBtn)
      li.appendChild(row)
      themeList.appendChild(li)
    }
  }

  async function loadState() {
    const resp = await fetch('/goal/state', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    applyState(await resp.json())
  }

  async function loadThemes() {
    const resp = await fetch('/goal/themes', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    renderThemes(Array.isArray(data.themes) ? data.themes : [])
  }

  async function refreshAll() {
    try {
      await Promise.all([loadThemes(), loadState()])
    } catch {
      saveStatus.textContent = 'Не удалось загрузить настройки сбора средств.'
    }
  }

  async function sendTest(payload, label) {
    try {
      const resp = await fetch('/goal/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(resp.status)
      applyState(await resp.json())
      testStatus.textContent = `${label}. Реальная база донатов не изменена.`
    } catch {
      testStatus.textContent = 'Не удалось обновить тестовую дельту.'
    }
  }

  test500Btn.addEventListener('click', () => sendTest({ delta: 500 }, 'Добавлено +500 к тесту'))
  test2000Btn.addEventListener('click', () => sendTest({ delta: 2000 }, 'Добавлено +2000 к тесту'))
  testResetBtn.addEventListener('click', () => sendTest({ reset: true }, 'Тестовая дельта сброшена'))

  sinceNowBtn.addEventListener('click', () => {
    sinceInput.value = new Date().toISOString()
  })

  form.addEventListener('submit', async event => {
    event.preventDefault()
    saveStatus.textContent = 'Сохраняем…'
    const payload = {
      title: titleInput.value.trim(),
      targetAmount: Number(targetInput.value || 10000),
      startOffset: Number(offsetInput.value || 0),
      currency: currencySelect.value,
      currencyFormat: formatSelect.value,
      includeGifts: includeGiftsBox.checked,
      showPercent: showPercentBox.checked,
      showRemaining: showRemainingBox.checked,
      sinceTimestamp: sinceInput.value.trim(),
      sourceMode: sourceSelect.value,
      externalProvider: sourceSelect.value === 'external' ? extProviderSelect.value : '',
      externalUrl: sourceSelect.value === 'external' ? extUrlInput.value.trim() : '',
      theme: themeSelect.value || 'classic',
      barColor: barColorInput.value,
      trackColor: trackColorInput.value,
      textColor: textColorInput.value,
      bgColor: bgTransparentBox.checked ? 'transparent' : bgColorInput.value
    }
    try {
      const resp = await fetch('/goal/settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      applyState(await resp.json())
      saveStatus.textContent = 'Настройки сбора сохранены.'
    } catch (err) {
      saveStatus.textContent = `Ошибка сохранения: ${err.message || 'проверьте поля'}`
    }
  })

  zipForm.addEventListener('submit', async event => {
    event.preventDefault()
    const file = zipFileInput.files && zipFileInput.files[0]
    if (!file) {
      themeStatus.textContent = 'Выберите ZIP-архив темы.'
      return
    }
    const fd = new FormData()
    fd.append('file', file)
    if (zipSlugInput.value.trim()) fd.append('slug', zipSlugInput.value.trim())
    if (zipNameInput.value.trim()) fd.append('name', zipNameInput.value.trim())
    try {
      const resp = await fetch('/goal/themes', { method: 'POST', body: fd })
      if (!resp.ok) throw new Error(await resp.text())
      const created = await resp.json()
      themeStatus.textContent = `Тема «${created.name}» добавлена.`
      zipFileInput.value = ''
      zipSlugInput.value = ''
      zipNameInput.value = ''
      await loadThemes()
    } catch (err) {
      themeStatus.textContent = `Ошибка загрузки темы: ${err.message || 'недопустимый архив'}`
    }
  })

  if (folderForm) {
    folderForm.addEventListener('submit', async event => {
      event.preventDefault()
      try {
        const resp = await fetch('/goal/themes', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            folderPath: folderPathInput.value.trim(),
            slug: folderSlugInput.value.trim()
          })
        })
        if (!resp.ok) throw new Error(await resp.text())
        const created = await resp.json()
        themeStatus.textContent = `Тема из папки «${created.name}» добавлена.`
        folderPathInput.value = ''
        folderSlugInput.value = ''
        await loadThemes()
      } catch (err) {
        themeStatus.textContent = `Ошибка импорта папки: ${err.message || 'проверьте путь'}`
      }
    })
  }

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail || detail.topic !== 'goal.updated') return
    try {
      applyState(JSON.parse(detail.data))
    } catch {
      // Ignore malformed payloads.
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-goal') {
      refreshAll()
    }
  })
})()
