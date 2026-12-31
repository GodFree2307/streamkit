const twitchMessages = {
  invalid: 'Проверьте Client ID. Для смены аккаунта сначала отключите Twitch.',
  expired: 'Срок входа истёк. Нажмите «Войти через Twitch» ещё раз.',
  denied: 'Вы отменили вход или Twitch отказал в доступе.',
  exchange: 'Не удалось войти. Проверьте Client ID, тип Public и адрес возврата в Twitch.',
  network: 'Twitch не отвечает. Open Stream Dashboard повторит проверку автоматически.',
  storage: 'Не удалось прочитать или сохранить вход. Проверьте доступ к папке Open Stream Dashboard.',
  local: 'Вход удалён на компьютере. Отзовите доступ в Twitch → Настройки → Подключения.',
  logout: 'Twitch отключён.'
}

const twitchStatus = document.querySelector('#twitch-status')
const clientId = document.querySelector('#client-id')
const twitchLogin = document.querySelector('#twitch-login')
const twitchLogout = document.querySelector('#twitch-logout')
const twitchDefaultHint = document.querySelector('#twitch-default-hint')
const twitchManualWrap = document.querySelector('#twitch-manual-wrap')
const twitchUseDefaultBtn = document.querySelector('#twitch-use-default')
const twitchDefaultInput = document.querySelector('#twitch-use-default-input')
const helpDetails = document.querySelector('#help')
let result = location.hash.slice(1)
if (result) history.replaceState(null, '', '/')

if (twitchUseDefaultBtn && twitchDefaultInput) {
  twitchUseDefaultBtn.addEventListener('click', () => {
    twitchDefaultInput.value = '1'
    clientId.required = false
    clientId.value = ''
    twitchLogin.requestSubmit()
  })
}

async function showTwitch() {
  try {
    const response = await fetch('/twitch/status', { cache: 'no-store' })
    if (!response.ok) throw new Error(response.status)
    const data = await response.json()
    const hasDefault = Boolean(data.hasDefaultClient)
    if (twitchDefaultInput) twitchDefaultInput.value = hasDefault ? '1' : '0'
    if (twitchDefaultHint) twitchDefaultHint.hidden = !hasDefault
    if (twitchManualWrap) {
      if (hasDefault) {
        twitchManualWrap.open = Boolean(data.clientId && !data.usingDefaultClient)
      } else {
        twitchManualWrap.open = true
      }
    }
    clientId.required = !hasDefault
    if (!clientId.value && (!hasDefault || !data.usingDefaultClient)) {
      clientId.value = data.clientId || ''
    }
    if (helpDetails) helpDetails.open = !hasDefault && !clientId.value
    twitchLogin.hidden = Boolean(data.session)
    twitchLogout.hidden = !data.session
    const message = twitchMessages[result] || twitchMessages[data.problem]
    twitchStatus.textContent = message || (data.login ? 'Подключён канал @' + data.login : 'Twitch не подключён.')
    result = ''
    window.dispatchEvent(new CustomEvent('osd:twitch-status', { detail: data }))
    if (data.session) setTimeout(showTwitch, 30000)
  } catch {
    twitchStatus.textContent = 'Панель недоступна. Проверьте, запущен ли Open Stream Dashboard, и обновите страницу.'
  }
}

clientId.addEventListener('input', () => {
  if (twitchDefaultInput) {
    twitchDefaultInput.value = clientId.value.trim() ? '0' : '1'
  }
})

showTwitch()
