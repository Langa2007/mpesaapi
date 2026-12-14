<script setup>
import { ref, onMounted, onUnmounted } from 'vue'

const phone = ref('')
const amount = ref(1)
const reference = ref('ORDER-1001')
const busy = ref(false)
const checking = ref(false)
const error = ref('')
const payment = ref(null)
const history = ref([])
const health = ref({ env: 'sandbox', configured: true, missing: [] })

let pollTimer = null

function stopPolling() {
  if (pollTimer) {
    clearInterval(pollTimer)
    pollTimer = null
  }
}

async function parseResponse(r) {
  const text = await r.text()
  let data = {}
  try {
    data = text ? JSON.parse(text) : {}
  } catch {
    data = {}
  }
  if (!r.ok) {
    const msg = data.details
      ? `${data.error || 'Request failed'}: ${data.details}`
      : (data.error || text || `Request failed (HTTP ${r.status})`)
    throw new Error(msg)
  }
  return data
}

async function loadHealth() {
  try {
    const r = await fetch('/health')
    if (r.ok) {
      health.value = await r.json()
    }
  } catch {
    // Backend may still be starting
  }
}

async function load() {
  try {
    const r = await fetch('/api/v1/payments')
    if (r.ok) {
      const j = await r.json()
      history.value = j.payments || []
    }
  } catch {
    // Ignore transient load error
  }
}

async function checkStatus(id = payment.value?.id, queryDaraja = true) {
  if (!id || checking.value) return
  checking.value = true
  try {
    const url = queryDaraja
      ? `/api/v1/payments/${id}/query`
      : `/api/v1/payments/${id}`
    const r = await fetch(url, { method: queryDaraja ? 'POST' : 'GET' })
    const j = await parseResponse(r)
    if (payment.value?.id === id) {
      payment.value = j
    }
    if (j.status !== 'pending') {
      stopPolling()
      await load()
    }
  } catch (e) {
    error.value = e.message
  } finally {
    checking.value = false
  }
}

function startPolling(id) {
  stopPolling()
  let ticks = 0
  pollTimer = setInterval(async () => {
    ticks += 1
    if (!payment.value || payment.value.id !== id || payment.value.status !== 'pending' || ticks > 15) {
      stopPolling()
      return
    }
    await checkStatus(id, ticks >= 2)
  }, 4000)
}

async function pay() {
  error.value = ''
  payment.value = null
  stopPolling()
  busy.value = true
  try {
    const r = await fetch('/api/v1/payments/stk-push', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        phone: phone.value,
        amount: Number(amount.value),
        accountReference: reference.value,
        description: 'Order payment'
      })
    })
    const j = await parseResponse(r)
    payment.value = j.payment
    await load()
    if (payment.value?.status === 'pending') {
      startPolling(payment.value.id)
    }
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

onMounted(async () => {
  await Promise.all([loadHealth(), load()])
})

onUnmounted(stopPolling)
</script>

<template>
  <main class="shell">
    <header>
      <div class="brandmark">M</div>
      <div>
        <p class="eyebrow">SAFARICOM DARAJA</p>
        <h1>M-Pesa Checkout</h1>
      </div>
      <span class="mode">
        Go API · {{ health.env === 'production' ? 'Production' : 'Safaricom Sandbox' }}
      </span>
    </header>

    <section class="intro">
      <h2>Secure mobile payments</h2>
      <p>Initiate an STK Push via Safaricom {{ health.env === 'production' ? 'Production' : 'Sandbox' }} and let the customer authorize on their phone.</p>
    </section>

    <p v-if="!health.configured && health.missing?.length" class="warn">
      Daraja configuration incomplete in <code>.env</code>: {{ health.missing.join(', ') }}
    </p>

    <div class="layout">
      <section class="panel">
        <h3>Request payment</h3>
        <form @submit.prevent="pay">
          <label>Customer phone</label>
          <input v-model="phone" placeholder="07XX XXX XXX or 2547XXXXXXXX" autocomplete="tel" required>
          <label>Amount (KES)</label>
          <input v-model.number="amount" type="number" min="1" max="250000" required>
          <label>Account reference</label>
          <input v-model="reference" maxlength="12" required>
          <button :disabled="busy">{{ busy ? 'Sending STK Push…' : 'Send STK Push' }}</button>
        </form>
        <p class="safe">Your customer enters their M-Pesa PIN on their handset. This app never collects or stores the PIN.</p>
        <p v-if="error" class="error">{{ error }}</p>

        <div v-if="payment" class="result">
          <div class="resulttop">
            <b>Payment result</b>
            <span class="status" :class="payment.status">{{ payment.status }}</span>
          </div>
          <p>Transaction: <code>{{ payment.id }}</code></p>
          <p v-if="payment.checkoutRequestId">Checkout: <code>{{ payment.checkoutRequestId }}</code></p>
          <p v-if="payment.merchantRequestId">Merchant: <code>{{ payment.merchantRequestId }}</code></p>
          <p v-if="payment.receipt">Receipt: <strong>{{ payment.receipt }}</strong></p>
          <p v-if="payment.resultDescription">{{ payment.resultDescription }}</p>
          <div v-if="payment.status === 'pending'" class="sim">
            <small>AWAITING M-PESA AUTHORIZATION</small>
            <div class="actions">
              <button type="button" class="secondary" :disabled="checking" @click="checkStatus(payment.id, true)">
                {{ checking ? 'Checking Daraja…' : 'Check status' }}
              </button>
            </div>
          </div>
        </div>
      </section>

      <section class="panel side">
        <h3>Payment flow</h3>
        <ol>
          <li><b>Submit payment</b><span>Backend sends STK Push to Safaricom Daraja {{ health.env === 'production' ? 'API' : 'Sandbox' }}.</span></li>
          <li><b>Customer authorizes</b><span>PIN is entered securely on M-Pesa handset prompt.</span></li>
          <li><b>Callback received</b><span>Daraja notifies your callback endpoint.</span></li>
          <li><b>Order updated</b><span>Backend records paid or failed result.</span></li>
        </ol>
        <div class="endpoint"><small>STK CALLBACK</small><code>POST /api/v1/callbacks/mpesa/stk</code></div>
        <div class="endpoint"><small>TIMEOUT CALLBACK</small><code>POST /api/v1/callbacks/mpesa/timeout</code></div>
      </section>
    </div>

    <section class="panel history">
      <div class="historyhead">
        <h3>Recent transactions</h3>
        <button class="refresh" @click="load">Refresh</button>
      </div>
      <div v-if="history.length" class="rows">
        <div v-for="p in history.slice().reverse().slice(0,8)" :key="p.id" class="row">
          <div>
            <b>{{ p.phone }}</b>
            <small>{{ p.accountReference }}<template v-if="p.receipt"> · {{ p.receipt }}</template></small>
          </div>
          <strong>KES {{ p.amount }}</strong>
          <span class="status" :class="p.status">{{ p.status }}</span>
        </div>
      </div>
      <p v-else class="empty">No transactions yet. Submit a payment to send a Safaricom Sandbox STK Push.</p>
    </section>

    <footer>Safaricom Daraja STK Push · No PIN collection</footer>
  </main>
</template>
