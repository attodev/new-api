'use strict';
// ── Shared popup system (terms / privacy / pricing) ──
// Used by /, /en, /guide, /en/guide.
const popupIsKo = document.documentElement.lang === 'ko';

// 전체 모델 가격표에 discount_percent를 반영할지 여부.
// true로 바꾸면 다시 할인가로 표시된다(문구도 함께 "프로모션 적용" 안내로 전환됨).
const SHOW_MODEL_DISCOUNT = false;

// ── 모델 단가($/1M) 계산: 가격표(popup.js)와 계산기(landing.js)가 함께 쓴다 ──
// billing_mode가 tiered_expr인 모델은 실제 과금 기준인 billing_expr를 실행해 단가를 구한다.
// 이런 모델의 model_ratio는 과금에 쓰이지 않고, 미설정 시 서버 기본값(37.5)이 내려온다.
// 표준 컨텍스트 기준으로 보여주기 위해 len=0으로 실행하고, 토큰 하나만 1로 둔 결과에서
// 전부 0일 때의 결과를 빼서 해당 토큰의 계수($/1M)를 얻는다.
// 요청 조건 배수(조건 ? 배수 : 1)는 기본 요청 기준인 1배로 본다. 그 밖에 요청·시간에 따라
// 값이 바뀌는 함수(param, header, hour, u 등)나 요청당 고정가(fixed)가 가격 자체를 정하면
// 단일 단가로 표현할 수 없으므로 null을 돌려준다. 숫자를 지어내지 않기 위함이다.
const BILLING_EXPR_VARS = ['p', 'c', 'len', 'cr', 'cc', 'cc1h', 'cc12h', 'img', 'img_cr', 'img_o', 'ai', 'ao'];
const BILLING_EXPR_FUNCS = {
  max: (a, b) => Math.max(a, b),
  min: (a, b) => Math.min(a, b),
  abs: (a) => Math.abs(a),
  ceil: (a) => Math.ceil(a),
  floor: (a) => Math.floor(a),
};

function tokenizeBillingExpr(src) {
  const tokens = [];
  const re = /\s*(?:(\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)|([A-Za-z_][A-Za-z0-9_]*)|("(?:[^"\\]|\\.)*")|(<=|>=|==|!=|&&|\|\||[<>+\-*/%()?:,!]))/y;
  let pos = 0;
  while (pos < src.length) {
    if (/^\s*$/.test(src.slice(pos))) break;
    re.lastIndex = pos;
    const m = re.exec(src);
    if (!m) throw new Error('unsupported token');
    pos = re.lastIndex;
    if (m[1] !== undefined) tokens.push({ type: 'num', value: Number(m[1]) });
    else if (m[2] !== undefined) tokens.push({ type: 'id', value: m[2] });
    else if (m[3] !== undefined) tokens.push({ type: 'str', value: JSON.parse(m[3]) });
    else tokens.push({ type: 'op', value: m[4] });
  }
  return tokens;
}

// 우선순위: ?: < || < && < ==,!= < 비교 < +,- < *,/,% < 단항 < 호출·괄호
function parseBillingExpr(src) {
  const tokens = tokenizeBillingExpr(src);
  let i = 0;
  const peek = () => tokens[i];
  const isOp = (v) => tokens[i] && tokens[i].type === 'op' && tokens[i].value === v;
  const expect = (v) => {
    if (!isOp(v)) throw new Error(`expected ${v}`);
    i++;
  };
  const binary = (next, ops) => () => {
    let left = next();
    while (tokens[i] && tokens[i].type === 'op' && ops.includes(tokens[i].value)) {
      const op = tokens[i++].value;
      left = { kind: 'bin', op, left, right: next() };
    }
    return left;
  };
  const primary = () => {
    const t = tokens[i++];
    if (!t) throw new Error('unexpected end');
    if (t.type === 'num' || t.type === 'str') return { kind: 'lit', value: t.value };
    if (t.type === 'op' && t.value === '(') {
      const inner = ternary();
      expect(')');
      return inner;
    }
    if (t.type === 'id') {
      if (!isOp('(')) return { kind: 'var', name: t.value };
      i++;
      const args = [];
      if (!isOp(')')) {
        args.push(ternary());
        while (isOp(',')) {
          i++;
          args.push(ternary());
        }
      }
      expect(')');
      return { kind: 'call', name: t.value, args };
    }
    throw new Error('unexpected token');
  };
  const unary = () => {
    if (isOp('-') || isOp('!')) {
      const op = tokens[i++].value;
      return { kind: 'unary', op, arg: unary() };
    }
    return primary();
  };
  const mul = binary(unary, ['*', '/', '%']);
  const add = binary(mul, ['+', '-']);
  const cmp = binary(add, ['<', '<=', '>', '>=']);
  const eq = binary(cmp, ['==', '!=']);
  const and = binary(eq, ['&&']);
  const or = binary(and, ['||']);
  function ternary() {
    const cond = or();
    if (!isOp('?')) return cond;
    i++;
    const yes = ternary();
    expect(':');
    return { kind: 'cond', cond, yes, no: ternary() };
  }
  const ast = ternary();
  if (peek()) throw new Error('trailing tokens');
  return ast;
}

function evalBillingExpr(node, vars) {
  switch (node.kind) {
    case 'lit':
      return node.value;
    case 'var':
      if (!(node.name in vars)) throw new Error(`unsupported variable ${node.name}`);
      return vars[node.name];
    case 'unary': {
      const v = evalBillingExpr(node.arg, vars);
      return node.op === '-' ? -v : !v;
    }
    case 'cond': {
      let matched;
      try {
        matched = evalBillingExpr(node.cond, vars);
      } catch (e) {
        // 요청 조건 배수는 "(요청 조건 ? 배수 : 1)" 형태로 저장된다(예: fast-mode면 6배).
        // 조건 없는 기본 요청에서는 1배이므로, 이 형태일 때만 1을 돌려 기본 가격을 표시한다.
        if (isRequestRuleFactor(node)) return 1;
        throw e;
      }
      return matched ? evalBillingExpr(node.yes, vars) : evalBillingExpr(node.no, vars);
    }
    case 'call': {
      // tier(name, value)는 값을 그대로 돌려준다. 그 외 미지원 함수는 단가로 표현 불가.
      if (node.name === 'tier' && node.args.length === 2) return evalBillingExpr(node.args[1], vars);
      const fn = BILLING_EXPR_FUNCS[node.name];
      if (!fn) throw new Error(`unsupported function ${node.name}`);
      return fn(...node.args.map((a) => evalBillingExpr(a, vars)));
    }
    case 'bin': {
      if (node.op === '&&') return evalBillingExpr(node.left, vars) && evalBillingExpr(node.right, vars);
      if (node.op === '||') return evalBillingExpr(node.left, vars) || evalBillingExpr(node.right, vars);
      const a = evalBillingExpr(node.left, vars);
      const b = evalBillingExpr(node.right, vars);
      switch (node.op) {
        case '+': return a + b;
        case '-': return a - b;
        case '*': return a * b;
        case '/': return a / b;
        case '%': return a % b;
        case '<': return a < b;
        case '<=': return a <= b;
        case '>': return a > b;
        case '>=': return a >= b;
        case '==': return a === b;
        case '!=': return a !== b;
      }
    }
  }
  throw new Error('unsupported expression');
}

function isRequestRuleFactor(node) {
  return node.yes.kind === 'lit' && typeof node.yes.value === 'number'
    && node.no.kind === 'lit' && node.no.value === 1;
}

function billingExprUnitPrice(expr) {
  // "v1:" 같은 버전 접두사는 제외한다.
  const body = String(expr).trim().replace(/^v\d+:/, '');
  const ast = parseBillingExpr(body);
  const run = (key) => {
    const vars = Object.fromEntries(BILLING_EXPR_VARS.map((name) => [name, 0]));
    if (key) vars[key] = 1;
    const value = evalBillingExpr(ast, vars);
    if (typeof value !== 'number' || !Number.isFinite(value)) throw new Error('non-numeric result');
    return value;
  };
  const base = run(null);
  return { input: run('p') - base, output: run('c') - base };
}

// 반환값: { input, output } ($/1M, 그룹 배율·할인 적용 전) 또는 단일 단가로 표현할 수 없으면 null.
function landingModelUnitPrice(model) {
  if (model.billing_mode === 'tiered_expr' && model.billing_expr) {
    try {
      return billingExprUnitPrice(model.billing_expr);
    } catch (e) {
      return null;
    }
  }
  if (model.quota_type !== 0) return null; // 요청당 과금 모델은 토큰 단가가 없다.
  // 표현식이 없는 기존 배율 모델: ratio 1 = $2 / 1M (QuotaPerUnit 500,000 기준, 기존 계산 유지).
  return {
    input: model.model_ratio * 2,
    output: model.model_ratio * model.completion_ratio * 2,
  };
}

const POPUP_STRINGS = {
  popupTerms:      popupIsKo ? '이용약관'                    : 'Terms of Service',
  popupPrivacy:    popupIsKo ? '개인정보처리방침'              : 'Privacy Policy',
  popupPricing:    popupIsKo ? '전체 모델 및 가격표'           : 'Full Model & Pricing Table',
  popupTermsUrl:   popupIsKo ? '/legal/terms.html'           : '/legal/terms_en.html',
  popupPrivacyUrl: popupIsKo ? '/legal/privacy.html'         : '/legal/privacy_en.html',
  pricingTitleFn: popupIsKo
    ? (d) => `전체 모델 및 가격표 <span class="popup-date">(${d} 기준)</span>`
    : (d) => `Full Model & Pricing <span class="popup-date">(as of ${d})</span>`,
  pricingNote: popupIsKo
    ? '가격은 프로모션 적용 금액이며, 시기 및 모델에 따라 달라질 수 있습니다.'
    : 'Prices reflect promotional rates and may vary over time and by model.',
  pricingLoading: popupIsKo ? '불러오는 중…'                 : 'Loading…',
  pricingError:   popupIsKo ? '가격 정보를 불러오지 못했습니다.' : 'Failed to load pricing data.',
  tableModel:     popupIsKo ? '모델명'                        : 'Model',
  tableInput:     popupIsKo ? '입력 단가 ($/M)'               : 'Input ($/M)',
  tableOutput:    popupIsKo ? '출력 단가 ($/M)'               : 'Output ($/M)',
  dynamicPrice:   popupIsKo ? '동적 가격'                     : 'Dynamic',
};

const POPUP_CONTENTS = {
  terms:   { title: POPUP_STRINGS.popupTerms,   iframe: POPUP_STRINGS.popupTermsUrl },
  privacy: { title: POPUP_STRINGS.popupPrivacy, iframe: POPUP_STRINGS.popupPrivacyUrl },
  pricing: { title: POPUP_STRINGS.popupPricing, wide: true, dynamic: true },
};

const MODAL_FOCUSABLE_SELECTOR = [
  'a[href]',
  'area[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'iframe',
  '[tabindex]:not([tabindex="-1"])',
].join(',');

function createAccessibleModal({ overlay, initialFocus, onClose }) {
  if (!overlay) return null;

  const modal = overlay.querySelector('.popup-modal');
  const backgroundState = new Map();
  let trigger = null;

  // The shared popup is rendered inside the footer template. Moving overlays to
  // the body allows every other top-level region to become inert while open.
  if (overlay.parentElement !== document.body) {
    document.body.appendChild(overlay);
  }

  function getFocusableElements() {
    return Array.from(modal.querySelectorAll(MODAL_FOCUSABLE_SELECTOR)).filter(
      (element) => element.getClientRects().length > 0,
    );
  }

  function setBackgroundInert(isInert) {
    if (isInert) {
      backgroundState.clear();
      Array.from(document.body.children).forEach((element) => {
        if (element === overlay) return;
        backgroundState.set(element, element.inert);
        element.inert = true;
      });
      return;
    }

    backgroundState.forEach((wasInert, element) => {
      if (element.isConnected) element.inert = wasInert;
    });
    backgroundState.clear();
  }

  function focusInitialElement() {
    const target = initialFocus?.() || getFocusableElements()[0] || modal;
    target.focus({ preventScroll: true });
  }

  function open(opener = document.activeElement) {
    if (overlay.classList.contains('open')) return;
    trigger = opener instanceof HTMLElement ? opener : null;
    overlay.classList.add('open');
    overlay.setAttribute('aria-hidden', 'false');
    document.body.style.overflow = 'hidden';
    setBackgroundInert(true);
    requestAnimationFrame(focusInitialElement);
  }

  function close() {
    if (!overlay.classList.contains('open')) return;
    overlay.classList.remove('open');
    overlay.setAttribute('aria-hidden', 'true');
    document.body.style.overflow = '';
    setBackgroundInert(false);

    const returnTarget = trigger;
    trigger = null;
    if (returnTarget?.isConnected) {
      requestAnimationFrame(() => returnTarget.focus({ preventScroll: true }));
    }
    onClose?.();
  }

  overlay.addEventListener('click', (event) => {
    if (event.target === overlay) close();
  });

  overlay.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      close();
      return;
    }
    if (event.key !== 'Tab') return;

    const focusable = getFocusableElements();
    if (focusable.length === 0) {
      event.preventDefault();
      modal.focus({ preventScroll: true });
      return;
    }

    const first = focusable[0];
    const last = focusable[focusable.length - 1];
    if (!focusable.includes(document.activeElement)) {
      event.preventDefault();
      (event.shiftKey ? last : first).focus();
      return;
    }
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  });

  return { open, close };
}

window.createAccessibleModal = createAccessibleModal;

(function wireLanguageSwitch() {
  const switcher = document.querySelector('.lang-switch');
  const trigger = switcher?.querySelector('.lang-switch-trigger') || switcher;
  if (!switcher || !trigger) return;

  function setOpen(isOpen) {
    switcher.classList.toggle('open', isOpen);
    trigger.setAttribute('aria-expanded', String(isOpen));
  }

  trigger.addEventListener('click', () => {
    setOpen(!switcher.classList.contains('open'));
  });
  switcher.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || !switcher.classList.contains('open')) return;
    event.preventDefault();
    setOpen(false);
    trigger.focus();
  });
  document.addEventListener('click', (event) => {
    if (!switcher.contains(event.target)) setOpen(false);
  });
})();

const popupOverlay = document.getElementById('popupOverlay');
function resetPopupContent() {
  popupOverlay.querySelector('.popup-modal').classList.remove('wide', 'pricing');
  document.getElementById('popupBody').replaceChildren();
}

const popupDialog = createAccessibleModal({
  overlay: popupOverlay,
  initialFocus: () => document.getElementById('popupTitle'),
  onClose: resetPopupContent,
});

function openPopup(title, key) {
  const overlay = popupOverlay;
  const modal   = overlay.querySelector('.popup-modal');
  const body    = document.getElementById('popupBody');
  const item    = POPUP_CONTENTS[key] || {};
  const popupTitle = document.getElementById('popupTitle');
  const popupNote = document.getElementById('popupNote');

  modal.classList.toggle('pricing', key === 'pricing');
  popupTitle.textContent = item.title || title;
  popupNote.textContent = '';
  popupNote.style.display = 'none';

  if (item.iframe) {
    modal.classList.add('wide');
    const iframe = document.createElement('iframe');
    iframe.className = 'popup-iframe';
    iframe.src = item.iframe;
    iframe.title = item.title || title;
    iframe.addEventListener('load', () => {
      iframe.contentDocument?.addEventListener('keydown', (event) => {
        if (event.key === 'Escape') closePopup();
      });
    });
    body.replaceChildren(iframe);
  } else if (item.dynamic && key === 'pricing') {
    modal.classList.add('wide');
    renderPricingTable(body);
  } else if (item.wide) {
    modal.classList.add('wide');
    body.innerHTML = item.body || '';
  } else {
    modal.classList.remove('wide');
    body.innerHTML = item.body || '';
  }

  popupDialog.open();
}

async function renderPricingTable(body) {
  const today = new Date();
  const dateStr = `${today.getFullYear()}/${String(today.getMonth()+1).padStart(2,'0')}/${String(today.getDate()).padStart(2,'0')}`;
  document.getElementById('popupTitle').innerHTML = POPUP_STRINGS.pricingTitleFn(dateStr);
  const popupNote = document.getElementById('popupNote');
  popupNote.textContent = POPUP_STRINGS.pricingNote;
  popupNote.style.display = '';

  body.innerHTML = `<p style="color:#6b7280;font-size:13px;text-align:center;padding:24px 0;">${POPUP_STRINGS.pricingLoading}</p>`;

  try {
    const res  = await fetch('/api/pricing');
    const json = await res.json();

    function getProvider(name) {
      if (name.startsWith('claude'))  return 'Anthropic';
      if (name.startsWith('gemini'))  return 'Google';
      if (name.startsWith('gpt') || name.startsWith('o1') || name.startsWith('o3') || name.startsWith('o4')) return 'OpenAI';
      return 'Other';
    }

    function getTier(name) {
      if (name.includes('haiku') || name.includes('flash-lite')) return 1;
      if (name.includes('sonnet') || (name.includes('flash') && !name.includes('lite'))) return 2;
      if (name.includes('opus') || name.includes('pro')) return 3;
      return 2;
    }

    const sorted = json.data.map((model) => ({
      ...model,
      model_name: String(model.model_name ?? ''),
    })).sort((a, b) => {
      const pa = getProvider(a.model_name), pb = getProvider(b.model_name);
      if (pa !== pb) return pa.localeCompare(pb);
      const ta = getTier(a.model_name), tb = getTier(b.model_name);
      if (ta !== tb) return ta - tb;
      return a.model_name.localeCompare(b.model_name);
    });

    body.innerHTML = `
      <div style="padding:20px 24px 0;">
        <table style="width:100%;border-collapse:collapse;">
          <thead style="position:sticky;top:0;z-index:1;">
            <tr style="background:#1f2937;">
              <th style="padding:10px 14px;color:#9ca3af;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:0.06em;text-align:left;border-bottom:1px solid #374151;">${POPUP_STRINGS.tableModel}</th>
              <th style="padding:10px 14px;color:#9ca3af;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:0.06em;text-align:right;border-bottom:1px solid #374151;">${POPUP_STRINGS.tableInput}</th>
              <th style="padding:10px 14px;color:#9ca3af;font-size:11px;font-weight:600;text-transform:uppercase;letter-spacing:0.06em;text-align:right;border-bottom:1px solid #374151;">${POPUP_STRINGS.tableOutput}</th>
            </tr>
          </thead>
          <tbody></tbody>
        </table>
      </div>
    `;

    const tableBody = body.querySelector('tbody');
    let lastProvider = '';
    sorted.forEach((m) => {
      // SHOW_MODEL_DISCOUNT=false면 정가로 노출(표시용, 실제 정산과 무관).
      // 나중에 할인을 다시 보여주려면 상단의 SHOW_MODEL_DISCOUNT만 true로 바꾸면 된다.
      const discount = SHOW_MODEL_DISCOUNT ? (m.discount_percent || 0) / 100 : 0;
      const unitPrice = landingModelUnitPrice(m);
      const formatUnit = (v) => (unitPrice ? `$${(v * (1 - discount)).toFixed(4)}` : POPUP_STRINGS.dynamicPrice);
      const inputPrice  = formatUnit(unitPrice && unitPrice.input);
      const outputPrice = formatUnit(unitPrice && unitPrice.output);
      const provider = getProvider(m.model_name);

      if (provider !== lastProvider) {
        const providerRow = document.createElement('tr');
        const providerCell = document.createElement('td');
        providerCell.colSpan = 3;
        providerCell.style.cssText = 'padding:12px 14px 4px;font-size:11px;font-weight:700;color:#0EA5E9;text-transform:uppercase;letter-spacing:0.08em;border-bottom:1px solid #374151;';
        providerCell.textContent = provider;
        providerRow.appendChild(providerCell);
        tableBody.appendChild(providerRow);
      }
      lastProvider = provider;

      const row = document.createElement('tr');
      const modelCell = document.createElement('td');
      modelCell.style.cssText = 'padding:10px 14px;color:#f9fafb;font-size:13px;border-bottom:1px solid #1f2937;';
      modelCell.textContent = m.model_name;

      const inputCell = document.createElement('td');
      inputCell.style.cssText = 'padding:10px 14px;color:#7dd3fc;font-size:13px;text-align:right;border-bottom:1px solid #1f2937;';
      inputCell.textContent = inputPrice;

      const outputCell = document.createElement('td');
      outputCell.style.cssText = 'padding:10px 14px;color:#7dd3fc;font-size:13px;text-align:right;border-bottom:1px solid #1f2937;';
      outputCell.textContent = outputPrice;

      row.append(modelCell, inputCell, outputCell);
      tableBody.appendChild(row);
    });
  } catch (e) {
    body.innerHTML = `<p style="color:#f87171;font-size:13px;text-align:center;padding:24px 0;">${POPUP_STRINGS.pricingError}</p>`;
  }
}

function closePopup() {
  popupDialog.close();
}

document.getElementById('popupClose').addEventListener('click', closePopup);
