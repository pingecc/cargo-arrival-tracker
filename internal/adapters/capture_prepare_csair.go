package adapters

import (
	"strings"
	"time"

	"github.com/go-rod/rod"
)

// 南方航空（784）截图前准备。
//
// 南航的追踪页必须「填单号 → 过滑块验证 → 提交」才会渲染结果表，
// 而滑块验证（ValidateImage.ashx）的验证记录与**发起验证的那个会话**绑定：
// 用独立的 HTTP 客户端扫出来的 imgid 再交给页面提交，服务端会回「您需要通过验证」。
// 所以这里把扫射直接放进页面上下文里发（fetch 同源、带页面的 cookie），
// 命中后再用 WebForms 的方式提交，页面就会停在带里程碑表的结果页。
const csairPrefixSelector = "#ctl00_ContentPlaceHolder1_txtPrefix"

// csairFillScript 关掉 Cookie 提示并把提单号拆成「前缀 + 序号」填进两个输入框。
const csairFillScript = `(code, serial) => {
  const setValue = (sel, value) => {
    const el = document.querySelector(sel);
    if (!el) return false;
    const desc = Object.getOwnPropertyDescriptor(el.constructor.prototype, 'value');
    if (desc && desc.set) desc.set.call(el, value); else el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  };
  const agree = document.querySelector('#btnReadTy');
  if (agree) agree.click();
  const first = setValue('#ctl00_ContentPlaceHolder1_txtPrefix', code);
  const second = setValue('#ctl00_ContentPlaceHolder1_txtNo', serial);
  return first && second;
}`

// csairSliderScript 在页面内扫射滑块：每个图 5 次机会（站点 retryCount=5），
// 位置 5..355 步长 5（与 HTTP 版扫射一致），两轮下来基本都能命中。
const csairSliderScript = `(auth) => {
  const newId = () => new Promise((resolve) => {
    const name = 'csaircb' + Math.floor(Math.random() * 1000000);
    let done = false;
    const finish = (id) => {
      if (done) return;
      done = true;
      try { delete window[name]; } catch (e) {}
      resolve(id);
    };
    window[name] = (data) => finish(data && data.id ? String(data.id) : '');
    const url = 'https://aircargo.csair.com/verify/verifyImage/getId?Authorization=' +
      encodeURIComponent(auth) +
      '&width=360&height=160&timeout=5&errorRange=5&retryCount=5&r=' +
      Math.floor(Math.random() * 1e8) + '&callback=' + name;
    const script = document.createElement('script');
    script.src = url;
    script.onerror = () => finish('');
    document.head.appendChild(script);
    setTimeout(() => finish(''), 5000);
  });

  const trySlide = async (imgId, x) => {
    try {
      const response = await fetch(
        '/ValidateImage.ashx?imgid=' + encodeURIComponent(imgId) + '&slidex=' + x,
        { method: 'POST', headers: { 'Content-Type': 'application/json; charset=utf-8' }, credentials: 'same-origin' });
      const text = await response.text();
      const match = text.match(/"resultCode"\s*:\s*"?(\d+)"?/);
      return match ? match[1] : '';
    } catch (e) {
      return 'err';
    }
  };

  return (async () => {
    const positions = [];
    for (let x = 5; x <= 355; x += 5) positions.push(x);
    for (let i = positions.length - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      const t = positions[i]; positions[i] = positions[j]; positions[j] = t;
    }
    let images = 0;
    for (let pass = 0; pass < 2; pass++) {
      for (let start = 0; start + 5 <= positions.length; start += 5) {
        const imgId = await newId();
        if (!imgId) continue;
        images++;
        for (let k = start; k < start + 5; k++) {
          if (await trySlide(imgId, positions[k]) === '0') {
            return { ok: true, imgid: imgId, hit: positions[k], images: images };
          }
        }
      }
    }
    return { ok: false, imgid: '', hit: 0, images: images };
  })();
}`

// csairSubmitScript 把验证通过的 imgid 写回表单并提交查询。
// 提交地址要带上 imgid（站点从 URL 里读），否则服务端会判「需要验证」。
const csairSubmitScript = `(code, serial, imgid) => {
  const hidden = document.querySelector('#ctl00_ContentPlaceHolder1_txtImgId');
  if (!hidden) return false;
  hidden.value = imgid;
  const box = document.querySelector('#ctl00_ContentPlaceHolder1_cbIsInter');
  if (box) box.checked = true;
  const form = document.querySelector('#aspnetForm');
  if (form) {
    form.action = './AgentAwbBrower.aspx?AwbPrefix=' + code + '&AwbNo=' + serial +
      '&menuID=1&imgid=' + encodeURIComponent(imgid);
  }
  try {
    $('#ctl00_ContentPlaceHolder1_btnBrow').click();
  } catch (e) {
    return false;
  }
  return true;
}`

// csairPrepareCapture 在南航追踪页上完成「填单号 → 过滑块 → 提交」，直到结果表渲染出来。
func csairPrepareCapture(page *rod.Page, awb string, timeout time.Duration) error {
	prefix, serial := splitAWB(strings.TrimSpace(awb))
	if strings.TrimSpace(prefix) == "" || strings.TrimSpace(serial) == "" {
		return Errorf("南航运单号不合法：%s（应为 784-XXXXXXXX）", awb)
	}
	ctx := page.GetContext()

	if _, err := page.Timeout(csairBound(timeout, 45*time.Second)).
		Element(csairPrefixSelector); err != nil {
		return Errorf("南航追踪页没有加载出查询框（可能被风控或网络异常），请稍后重试")
	}

	filled, err := page.Timeout(csairBound(timeout, 20*time.Second)).
		Eval(csairFillScript, prefix, serial)
	if err != nil {
		return Errorf("南航查询页填单失败：%v", err)
	}
	if filled == nil || !filled.Value.Bool() {
		return Errorf("南航查询页找不到 AWB 输入框，无法自动填单")
	}

	swept, err := page.Timeout(csairBound(timeout, 150*time.Second)).
		Eval(csairSliderScript, csairAuthQuery)
	if err != nil {
		return Errorf("南航滑块验证执行失败：%v（可稍后重试）", err)
	}
	if swept == nil || !swept.Value.Get("ok").Bool() {
		images := 0
		if swept != nil {
			images = swept.Value.Get("images").Int()
		}
		return Errorf("南航滑块验证未通过（试了 %d 张图），请稍后重试", images)
	}
	imageID := swept.Value.Get("imgid").Str()

	submitted, err := page.Timeout(csairBound(timeout, 30*time.Second)).
		Eval(csairSubmitScript, prefix, serial, imageID)
	if err != nil {
		return Errorf("南航查询提交失败：%v", err)
	}
	if submitted == nil || !submitted.Value.Bool() {
		return Errorf("南航查询提交失败：找不到查询表单")
	}

	deadline := time.Now().Add(csairBound(timeout, 60*time.Second))
	for {
		switch csairResultState(page) {
		case 1:
			return nil
		case -1:
			return Errorf("南航拒绝了这次滑块验证（验证记录已失效），请重试")
		}
		if time.Now().After(deadline) {
			return Errorf("南航查询结果没有渲染出来，请稍后重试")
		}
		select {
		case <-ctx.Done():
			return Errorf("南航查询被取消")
		default:
		}
		sleepWithContext(ctx, 400*time.Millisecond)
	}
}

// csairResultState 1=结果表已有数据行，-1=站点回「需要验证」，0=还在等。
func csairResultState(page *rod.Page) int {
	script := `() => {
      const table = document.querySelector('#ctl00_ContentPlaceHolder1_gvCargoState');
      if (table) {
        const rows = table.querySelectorAll('tbody tr');
        return rows.length > 1 ? 1 : 0;
      }
      const body = document.body ? document.body.innerText : '';
      return body.indexOf('您需要通过验证') >= 0 ? -1 : 0;
    }`
	result, err := page.Timeout(5 * time.Second).Eval(script)
	if err != nil || result == nil {
		return 0
	}
	return result.Value.Int()
}

// csairBound 取「配置的截图超时」和「这一步的兜底上限」里较小的那个。
func csairBound(timeout, cap time.Duration) time.Duration {
	if timeout <= 0 {
		return cap
	}
	if timeout < cap {
		return timeout
	}
	return cap
}