(() => {
  const widgetSelect = document.querySelector('#ds-widget-select')
  const widgetDeleteBtn = document.querySelector('#ds-widget-delete')
  const overlayUrlInput = document.querySelector('#ds-overlay-url')
  const copyUrlBtn = document.querySelector('#ds-copy-url')
  const copyStatus = document.querySelector('#ds-copy-status')
  const previewFrame = document.querySelector('#ds-preview-frame')

  const widgetForm = document.querySelector('#ds-widget-form')
  const slugInput = document.querySelector('#ds-slug')
  const nameInput = document.querySelector('#ds-name')
  const titleInput = document.querySelector('#ds-title')
  const modeSelect = document.querySelector('#ds-mode')
  const windowSelect = document.querySelector('#ds-window')
  const presetSelect = document.querySelector('#ds-preset')
  const limitInput = document.querySelector('#ds-limit')
  const currencySelect = document.querySelector('#ds-currency')
  const formatSelect = document.querySelector('#ds-format')
  const revealSelect = document.querySelector('#ds-reveal')
  const maxNameInput = document.querySelector('#ds-max-name')
  const anonLabelInput = document.querySelector('#ds-anon-label')
  const tzInput = document.querySelector('#ds-timezone')
  const includeGiftsBox = document.querySelector('#ds-include-gifts')
  const showAnonBox = document.querySelector('#ds-show-anon')
  const showMessagesBox = document.querySelector('#ds-show-messages')
  const carouselWrap = document.querySelector('#ds-carousel-wrap')
  const carouselIntervalInput = document.querySelector('#ds-carousel-interval')
  const bgColorInput = document.querySelector('#ds-bg-color')
  const bgTransBox = document.querySelector('#ds-bg-transparent')
  const cardColorInput = document.querySelector('#ds-card-color')
  const cardTransBox = document.querySelector('#ds-card-transparent')
  const textColorInput = document.querySelector('#ds-text-color')
  const accentColorInput = document.querySelector('#ds-accent-color')
  const widgetStatus = document.querySelector('#ds-widget-status')

  const annForm = document.querySelector('#ds-ann-form')
  const annCurrency = document.querySelector('#ds-ann-currency')
  const annFormat = document.querySelector('#ds-ann-format')
  const annTz = document.querySelector('#ds-ann-timezone')
  const annDuration = document.querySelector('#ds-ann-duration')
  const annIncludeGifts = document.querySelector('#ds-ann-include-gifts')
  const annStatus = document.querySelector('#ds-ann-status')
  const annLogList = document.querySelector('#ds-ann-log')

  const sumWindow = document.querySelector('#ds-sum-window')
  const sumTemplate = document.querySelector('#ds-sum-template')
  const sumAutoOffline = document.querySelector('#ds-sum-auto-offline')
  const sumOverlayFlash = document.querySelector('#ds-sum-overlay-flash')
  const sumSendEmpty = document.querySelector('#ds-sum-send-empty')
  const sumPreview = document.querySelector('#ds-sum-preview')
  const sumMeta = document.querySelector('#ds-sum-meta')
  const sumCopyBtn = document.querySelector('#ds-sum-copy')
  const sumSendBtn = document.querySelector('#ds-sum-send')
  const sumStatus = document.querySelector('#ds-sum-status')

  if (!widgetForm) return

  const hexRE = /^#[0-9a-fA-F]{6}$/
  let widgets = []
  let activeId = 'default'
  let deleteArmed = false
  let deleteTimer = null
  let lastFocusedInput = sumTemplate

  const ruleKinds = ['step', 'target', 'record', 'newLeader']
  const presetsMeta = {
    ticker: { name: 'Бегущая строка', mode: 'recent', preset: 'ticker', window: 'stream', limit: 5 },
    podium: { name: 'Пьедестал (топ 3)', mode: 'top_donors', preset: 'podium', window: 'stream', limit: 3 },
    carousel: { name: 'Карусель статистики', mode: 'carousel', preset: 'list', window: 'stream', limit: 5 },
    biggest: { name: 'Крупнейший донат', mode: 'biggest', preset: 'gold', window: 'all', limit: 1 }
  }

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function pushPreviewMessage(topic, payloadObj) {
    if (!previewFrame || !previewFrame.contentWindow) return
    try {
      previewFrame.contentWindow.postMessage({
        type: 'osd.sse',
        topic,
        data: JSON.stringify(payloadObj)
      }, location.origin)
    } catch {
      // Ignore detached frames.
    }
  }

  function updateOverlayLinks() {
    const target = `/overlay/donate/stats/${encodeURIComponent(activeId)}`
    overlayUrlInput.value = new URL(target, location.href).href
    previewFrame.src = `${target}?preview=1`
  }

  function syncCarouselVisibility() {
    carouselWrap.hidden = modeSelect.value !== 'carousel'
  }
  modeSelect.addEventListener('change', syncCarouselVisibility)

  function fillWidgetForm(w) {
    if (!w) return
    slugInput.value = w.id || ''
    nameInput.value = w.name || ''
    titleInput.value = w.title || ''
    modeSelect.value = w.mode || 'top_donors'
    windowSelect.value = w.window || 'stream'
    presetSelect.value = w.preset || 'list'
    limitInput.value = String(w.limit || 5)
    currencySelect.value = w.currency || 'RUB'
    formatSelect.value = w.currencyFormat || 'symbol'
    revealSelect.value = w.revealMode || 'simultaneous'
    maxNameInput.value = String(w.maxNameLength || 24)
    anonLabelInput.value = w.anonymousLabel || 'Аноним'
    tzInput.value = w.timezone || ''
    includeGiftsBox.checked = w.includeGifts !== false
    showAnonBox.checked = w.showAnonymous !== false
    showMessagesBox.checked = w.showMessages !== false
    carouselIntervalInput.value = String(w.carouselIntervalSec || 8)
    const blocks = new Set(Array.isArray(w.carouselBlocks) ? w.carouselBlocks : ['top_donors', 'biggest', 'latest', 'period_total'])
    document.querySelectorAll('[data-carousel-block]').forEach(box => {
      box.checked = blocks.has(box.dataset.carouselBlock)
    })
    bgTransBox.checked = w.bgColor === 'transparent'
    bgColorInput.value = hexRE.test(w.bgColor || '') ? w.bgColor : '#14131a'
    cardTransBox.checked = w.cardColor === 'transparent'
    cardColorInput.value = hexRE.test(w.cardColor || '') ? w.cardColor : '#1c1b24'
    textColorInput.value = hexRE.test(w.textColor || '') ? w.textColor : '#f2eff8'
    accentColorInput.value = hexRE.test(w.accentColor || '') ? w.accentColor : '#abf2d0'
    widgetDeleteBtn.disabled = w.id === 'default'
    resetDeleteConfirm()
    syncCarouselVisibility()
  }

  function renderWidgetSelect() {
    clearEl(widgetSelect)
    for (const w of widgets) {
      const opt = document.createElement('option')
      opt.value = w.id
      opt.textContent = `${w.name} (${w.id})`
      if (w.id === activeId) opt.selected = true
      widgetSelect.appendChild(opt)
    }
  }

  function resetDeleteConfirm() {
    deleteArmed = false
    deleteTimer && clearTimeout(deleteTimer)
    deleteTimer = null
    widgetDeleteBtn.classList.remove('is-confirm')
    widgetDeleteBtn.textContent = 'Удалить виджет'
  }

  widgetSelect.addEventListener('change', () => {
    activeId = widgetSelect.value || 'default'
    const match = widgets.find(w => w.id === activeId)
    if (match) fillWidgetForm(match)
    updateOverlayLinks()
  })

  copyUrlBtn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(overlayUrlInput.value)
      copyStatus.textContent = 'URL оверлея скопирован.'
    } catch {
      overlayUrlInput.focus()
      overlayUrlInput.select()
      copyStatus.textContent = 'Скопируйте выделенный URL сочетанием Ctrl+C.'
    }
  })

  async function loadWidgets(preferId) {
    const resp = await fetch('/donate/stats/widgets', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    widgets = Array.isArray(data.widgets) ? data.widgets : []
    if (preferId && widgets.some(w => w.id === preferId)) {
      activeId = preferId
    } else if (!widgets.some(w => w.id === activeId)) {
      activeId = widgets[0] ? widgets[0].id : 'default'
    }
    renderWidgetSelect()
    const match = widgets.find(w => w.id === activeId)
    if (match) fillWidgetForm(match)
    updateOverlayLinks()
  }

  function collectWidgetPayload() {
    const blocks = []
    document.querySelectorAll('[data-carousel-block]').forEach(box => {
      if (box.checked) blocks.push(box.dataset.carouselBlock)
    })
    return {
      name: nameInput.value.trim(),
      title: titleInput.value.trim(),
      mode: modeSelect.value,
      window: windowSelect.value,
      preset: presetSelect.value,
      limit: Number(limitInput.value || 5),
      currency: currencySelect.value,
      currencyFormat: formatSelect.value,
      timezone: tzInput.value.trim(),
      includeGifts: includeGiftsBox.checked,
      showAnonymous: showAnonBox.checked,
      anonymousLabel: anonLabelInput.value.trim() || 'Аноним',
      showMessages: showMessagesBox.checked,
      maxNameLength: Number(maxNameInput.value || 24),
      revealMode: revealSelect.value,
      carouselBlocks: blocks.length ? blocks : ['top_donors', 'biggest', 'latest', 'period_total'],
      carouselIntervalSec: Number(carouselIntervalInput.value || 8),
      bgColor: bgTransBox.checked ? 'transparent' : bgColorInput.value,
      cardColor: cardTransBox.checked ? 'transparent' : cardColorInput.value,
      textColor: textColorInput.value,
      accentColor: accentColorInput.value
    }
  }

  widgetForm.addEventListener('submit', async event => {
    event.preventDefault()
    widgetStatus.textContent = 'Сохраняем…'
    const payload = collectWidgetPayload()
    try {
      const resp = await fetch(`/donate/stats/widgets/${encodeURIComponent(activeId)}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      await loadWidgets(saved.id)
      pushPreviewMessage('donatestats.updated', { reason: 'widget_saved' })
      widgetStatus.textContent = `Виджет «${saved.name}» сохранён.`
    } catch (err) {
      widgetStatus.textContent = `Ошибка сохранения: ${err.message || 'проверьте поля'}`
    }
  })

  widgetDeleteBtn.addEventListener('click', async () => {
    if (activeId === 'default') return
    if (!deleteArmed) {
      deleteArmed = true
      widgetDeleteBtn.classList.add('is-confirm')
      widgetDeleteBtn.textContent = 'Точно удалить?'
      deleteTimer = setTimeout(resetDeleteConfirm, 5000)
      return
    }
    resetDeleteConfirm()
    try {
      const resp = await fetch(`/donate/stats/widgets/${encodeURIComponent(activeId)}`, { method: 'DELETE' })
      if (!resp.ok) throw new Error(await resp.text())
      widgetStatus.textContent = 'Виджет удалён.'
      await loadWidgets('default')
    } catch {
      widgetStatus.textContent = 'Не удалось удалить виджет.'
    }
  })

  document.querySelectorAll('[data-ds-create]').forEach(btn => {
    btn.addEventListener('click', async () => {
      const meta = presetsMeta[btn.dataset.dsCreate]
      if (!meta) return
      btn.disabled = true
      try {
        const resp = await fetch('/donate/stats/widgets', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            name: meta.name,
            mode: meta.mode,
            preset: meta.preset,
            window: meta.window,
            limit: meta.limit,
            currency: currencySelect.value || 'RUB',
            currencyFormat: formatSelect.value || 'symbol',
            includeGifts: true,
            showAnonymous: true,
            showMessages: true
          })
        })
        if (!resp.ok) throw new Error(await resp.text())
        const created = await resp.json()
        await loadWidgets(created.id)
        widgetStatus.textContent = `Создан виджет «${created.name}».`
      } catch (err) {
        widgetStatus.textContent = `Не удалось создать виджет: ${err.message || ''}`
      } finally {
        btn.disabled = false
      }
    })
  })

  function readRuleFromForm(kind) {
    const enabledEl = document.querySelector(`#ds-rule-${kind}-enabled`)
    const flashEl = document.querySelector(`#ds-rule-${kind}-flash`)
    const chatEl = document.querySelector(`#ds-rule-${kind}-chat`)
    const soundEl = document.querySelector(`#ds-rule-${kind}-sound`)
    const scopeEl = document.querySelector(`#ds-rule-${kind}-scope`)
    const tplEl = document.querySelector(`#ds-rule-${kind}-tpl`)
    const obj = {
      enabled: enabledEl.checked,
      overlayFlash: flashEl.checked,
      sendChat: chatEl.checked,
      sound: soundEl.value,
      scope: scopeEl.value,
      template: tplEl.value.trim()
    }
    if (kind === 'step') obj.stepAmount = Number(document.querySelector('#ds-rule-step-amount').value || 1000)
    if (kind === 'target') obj.targetAmount = Number(document.querySelector('#ds-rule-target-amount').value || 5000)
    return obj
  }

  function fillRuleToForm(kind, rule) {
    if (!rule) return
    document.querySelector(`#ds-rule-${kind}-enabled`).checked = Boolean(rule.enabled)
    document.querySelector(`#ds-rule-${kind}-flash`).checked = rule.overlayFlash !== false
    document.querySelector(`#ds-rule-${kind}-chat`).checked = Boolean(rule.sendChat)
    document.querySelector(`#ds-rule-${kind}-sound`).value = rule.sound || 'chime'
    document.querySelector(`#ds-rule-${kind}-scope`).value = rule.scope || 'stream'
    document.querySelector(`#ds-rule-${kind}-tpl`).value = rule.template || ''
    if (kind === 'step') document.querySelector('#ds-rule-step-amount').value = String(rule.stepAmount || 1000)
    if (kind === 'target') document.querySelector('#ds-rule-target-amount').value = String(rule.targetAmount || 5000)
  }

  function renderLog(entries) {
    clearEl(annLogList)
    if (!Array.isArray(entries) || !entries.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Срабатываний пока не было.'
      annLogList.appendChild(li)
      return
    }
    for (const item of entries) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const meta = document.createElement('span')
      meta.className = 'meta'
      meta.style.margin = '0'
      const flags = []
      if (item.flashed) flags.push('оверлей')
      if (item.sentChat) flags.push('чат')
      meta.textContent = `${item.kind} · ${flags.join(', ') || 'лог'}`
      const text = document.createElement('span')
      text.textContent = item.message || ''
      li.append(meta, text)
      annLogList.appendChild(li)
    }
  }

  async function loadAnnouncements() {
    const resp = await fetch('/donate/stats/announcements', { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    const cfg = data.settings || {}
    annCurrency.value = cfg.currency || 'RUB'
    annFormat.value = cfg.currencyFormat || 'symbol'
    annTz.value = cfg.timezone || ''
    annDuration.value = String(cfg.flashDurationMs || 6000)
    annIncludeGifts.checked = cfg.includeGifts !== false
    ruleKinds.forEach(k => fillRuleToForm(k, cfg[k]))
    sumWindow.value = cfg.summaryWindow || 'stream'
    sumTemplate.value = cfg.summaryTemplate || ''
    sumAutoOffline.checked = Boolean(cfg.summaryAutoSendOnOffline)
    sumOverlayFlash.checked = cfg.summaryOverlayFlash !== false
    sumSendEmpty.checked = Boolean(cfg.summarySendWhenEmpty)
    renderLog(data.log)
  }

  async function loadSummary() {
    const win = encodeURIComponent(sumWindow.value || 'stream')
    const resp = await fetch(`/donate/stats/summary?window=${win}`, { cache: 'no-store' })
    if (!resp.ok) throw new Error(resp.status)
    const data = await resp.json()
    sumPreview.textContent = data.message || ''
    const st = data.stats || {}
    sumMeta.textContent = `Сумма: ${st.formattedTotal || '0'} · Донатов: ${st.donationCount || 0} · Уникальных: ${st.donorCount || 0}`
  }

  sumWindow.addEventListener('change', () => {
    loadSummary().catch(() => {})
  })

  annForm.addEventListener('submit', async event => {
    event.preventDefault()
    annStatus.textContent = 'Сохраняем…'
    const payload = {
      currency: annCurrency.value,
      currencyFormat: annFormat.value,
      timezone: annTz.value.trim(),
      flashDurationMs: Number(annDuration.value || 6000),
      includeGifts: annIncludeGifts.checked,
      step: readRuleFromForm('step'),
      target: readRuleFromForm('target'),
      record: readRuleFromForm('record'),
      newLeader: readRuleFromForm('newLeader'),
      summaryTemplate: sumTemplate.value.trim(),
      summaryWindow: sumWindow.value,
      summaryAutoSendOnOffline: sumAutoOffline.checked,
      summaryOverlayFlash: sumOverlayFlash.checked,
      summarySendWhenEmpty: sumSendEmpty.checked
    }
    try {
      const resp = await fetch('/donate/stats/announcements', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      const saved = await resp.json()
      renderLog(saved.log)
      await loadSummary()
      annStatus.textContent = 'Триггеры и шаблон итогов сохранены.'
    } catch (err) {
      annStatus.textContent = `Ошибка сохранения: ${err.message || 'проверьте поля'}`
    }
  })

  document.querySelectorAll('[data-ds-test]').forEach(btn => {
    btn.addEventListener('click', async () => {
      const kind = btn.dataset.dsTest
      try {
        const resp = await fetch('/donate/stats/announcements/test', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ kind })
        })
        if (!resp.ok) throw new Error(resp.status)
        const flash = await resp.json()
        pushPreviewMessage('donatestats.flash', flash)
        annStatus.textContent = `Тестовое оповещение (${kind}) отправлено в оверлей.`
        loadAnnouncements().catch(() => {})
      } catch {
        annStatus.textContent = 'Не удалось отправить тестовое оповещение.'
      }
    })
  })

  document.querySelectorAll('#panel-donatestats input[type="text"], #panel-donatestats textarea').forEach(el => {
    el.addEventListener('focus', () => {
      lastFocusedInput = el
    })
  })

  document.querySelectorAll('[data-ds-var]').forEach(btn => {
    btn.addEventListener('click', () => {
      const token = btn.dataset.dsVar
      const targetId = btn.dataset.dsTarget
      const input = targetId ? document.querySelector(`#${targetId}`) : lastFocusedInput
      if (!input) return
      const start = input.selectionStart != null ? input.selectionStart : input.value.length
      const end = input.selectionEnd != null ? input.selectionEnd : start
      input.value = input.value.slice(0, start) + token + input.value.slice(end)
      input.focus()
      const pos = start + token.length
      if (input.setSelectionRange) input.setSelectionRange(pos, pos)
    })
  })

  sumCopyBtn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(sumPreview.textContent || '')
      sumStatus.textContent = 'Текст итогов скопирован.'
    } catch {
      sumStatus.textContent = 'Не удалось скопировать текст.'
    }
  })

  sumSendBtn.addEventListener('click', async () => {
    sumSendBtn.disabled = true
    try {
      const resp = await fetch('/donate/stats/summary/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          window: sumWindow.value,
          chat: true,
          flash: sumOverlayFlash.checked
        })
      })
      if (!resp.ok) throw new Error(await resp.text())
      const res = await resp.json()
      sumPreview.textContent = res.message || ''
      sumStatus.textContent = res.sent ? 'Итоги отправлены в очередь чата и оверлей.' : 'Итоги показаны в оверлее (проверьте подключение чат-бота для отправки в чат).'
      if (res.flashed) {
        pushPreviewMessage('donatestats.flash', {
          kind: 'summary',
          title: 'Итоги стрима',
          message: res.message,
          sound: 'chime',
          durationMs: Number(annDuration.value || 6000)
        })
      }
      loadAnnouncements().catch(() => {})
    } catch (err) {
      sumStatus.textContent = `Не удалось отправить итоги: ${err.message || ''}`
    } finally {
      sumSendBtn.disabled = false
    }
  })

  async function refreshAll() {
    try {
      await Promise.all([loadWidgets(), loadAnnouncements()])
      await loadSummary()
    } catch {
      widgetStatus.textContent = 'Не удалось загрузить статистику донатов.'
    }
  }

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail) return
    if (detail.topic === 'donatestats.updated') {
      loadSummary().catch(() => {})
      loadAnnouncements().catch(() => {})
    } else if (detail.topic === 'donatestats.flash') {
      loadAnnouncements().catch(() => {})
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-donatestats') {
      refreshAll()
    }
  })
})()
