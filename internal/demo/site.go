// Package demo 内置演示航司站点，用于离线验证整条抓取链路（非真实航班数据）。
//
// 对应 Python 版 app/demo_site.py：保持同样的 HTML 结构与数据口径，
// 便于用 extract 规则解析；随机数改为自实现哈希种子（Python 的 MT 无法复现）。
package demo

import (
	"hash/fnv"
	"math/rand"
	"strings"
	"time"
)

type route struct {
	origin      string
	destination string
	duration    int // 分钟
}

type twoLegRoute struct {
	origin      string
	via         string
	destination string
	first       int // 第一程分钟
	layover     int // 中转停留分钟
	second      int // 第二程分钟
}

var oneLegRoutes = []route{
	{"PVG", "FRA", 710},
	{"CAN", "AMS", 690},
	{"SZX", "LAX", 750},
	{"HKG", "ORD", 850},
	{"PEK", "CDG", 640},
	{"PVG", "JFK", 780},
	{"CTU", "AMS", 700},
}

var twoLegRoutes = []twoLegRoute{
	{"PVG", "FRA", "JFK", 600, 110, 480},
	{"HKG", "ORD", "MIA", 780, 140, 300},
	{"CAN", "AMS", "CDG", 660, 100, 380},
}

// flightPrefix 演示航司的航班号前缀。
var flightPrefix = map[string]string{"888": "D8", "777": "S7"}

type leg struct {
	flightNo    string
	origin      string
	destination string
	departure   string
	arrival     string
	status      string
	arrivalTime time.Time
}

func seedFor(code, awb string) int64 {
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(code + ":" + awb))
	return int64(hasher.Sum64() & 0x7fffffffffffffff)
}

// BuildFlights 根据运单号生成稳定的模拟航班（同一运单号每次结果一致）。
func BuildFlights(code, awb string, now time.Time) []leg {
	current := now.Truncate(time.Minute)
	rng := rand.New(rand.NewSource(seedFor(code, awb)))
	prefix := flightPrefix[code]
	if prefix == "" {
		prefix = "X0"
	}
	baseDeparture := current.Add(time.Duration(rng.Intn(25)+2) * time.Hour)

	if strings.HasSuffix(awb, "9") {
		return nil
	}

	legs := make([]leg, 0, 2)
	if rng.Float64() < 0.4 {
		picked := twoLegRoutes[rng.Intn(len(twoLegRoutes))]
		firstArrival := baseDeparture.Add(time.Duration(picked.first) * time.Minute)
		secondDeparture := firstArrival.Add(time.Duration(picked.layover) * time.Minute)
		secondArrival := secondDeparture.Add(time.Duration(picked.second) * time.Minute)
		legs = append(legs,
			newLeg(prefix, rng, picked.origin, picked.via, baseDeparture, firstArrival),
			newLeg(prefix, rng, picked.via, picked.destination, secondDeparture, secondArrival),
		)
	} else {
		picked := oneLegRoutes[rng.Intn(len(oneLegRoutes))]
		arrival := baseDeparture.Add(time.Duration(picked.duration) * time.Minute)
		legs = append(legs, newLeg(prefix, rng, picked.origin, picked.destination, baseDeparture, arrival))
	}

	for index := range legs {
		legs[index].status = statusFor(legs[index].arrivalTime, rng, current)
	}
	return legs
}

func newLeg(prefix string, rng *rand.Rand, origin, destination string, departure, arrival time.Time) leg {
	return leg{
		flightNo:    prefix + itoa(100+rng.Intn(900)),
		origin:      origin,
		destination: destination,
		departure:   formatFlightTime(departure),
		arrival:     formatFlightTime(arrival),
		arrivalTime: arrival,
	}
}

func statusFor(arrival time.Time, rng *rand.Rand, now time.Time) string {
	if rng.Float64() < 0.15 {
		return "延误"
	}
	if !arrival.After(now) {
		return "已落地"
	}
	return "预计到达"
}

func formatFlightTime(value time.Time) string {
	return strings.ToUpper(value.Format("02Jan2006 15:04"))
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 4)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

// RenderPage 返回 (HTTP 状态码, HTML)。以 00 结尾的运单模拟上游站点故障。
func RenderPage(code, awb, airlineName string) (int, string) {
	if strings.HasSuffix(awb, "00") {
		return 502, errorPage(airlineName)
	}

	flights := BuildFlights(code, awb, time.Now())
	updated := time.Now().Format("2006-01-02 15:04")

	rows := make([]string, 0, len(flights))
	for _, flight := range flights {
		rows = append(rows, "<tr>\n      <td>"+flight.flightNo+"</td>\n      <td>"+flight.origin+
			"</td>\n      <td>"+flight.departure+"</td>\n      <td>"+flight.destination+
			"</td>\n      <td><strong>"+flight.arrival+"</strong></td>\n      <td><span class=\"status\">"+
			flight.status+"</span></td>\n    </tr>")
	}

	body := ""
	if len(flights) == 0 {
		body = `
  <div class="empty">
    <h2>未查询到轨迹信息</h2>
    <p>请确认运单号是否正确，或稍后再试。</p>
  </div>`
	} else {
		body = `
  <table id="flight-table">
    <thead>
      <tr><th>航班号</th><th>起飞站</th><th>起飞时间</th><th>目的站</th><th>落地时间</th><th>状态</th></tr>
    </thead>
    <tbody>
    ` + strings.Join(rows, "\n") + `
    </tbody>
  </table>
  <p class="updated">数据更新时间：` + updated + `</p>`
	}

	page := `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<title>` + airlineName + ` - 货运轨迹查询</title>
<style>
  body { margin: 0; background: #f4f6f9; color: #1f2937;
         font-family: "Microsoft YaHei", "PingFang SC", Arial, sans-serif; }
  header { background: linear-gradient(120deg, #0b4f8a, #1677c8); color: #fff;
            padding: 26px 32px; }
  main { max-width: 980px; margin: 28px auto; padding: 0 20px; }
  .card { background: #fff; border-radius: 12px; padding: 24px; }
  table { width: 100%; border-collapse: collapse; font-size: 14px; }
  th { background: #eef4fb; color: #33506b; text-align: left; padding: 10px 12px; }
  td { padding: 11px 12px; border-bottom: 1px solid #eef1f5; }
  .status { background: #e7f7ee; color: #0f7b45; border-radius: 999px;
             padding: 3px 10px; font-size: 12px; }
  .updated { color: #8a94a6; font-size: 12px; margin: 14px 0 0; }
  .empty { text-align: center; padding: 40px 10px; color: #5b6675; }
</style>
</head>
<body>
<header>
  <h1>` + airlineName + ` 货运轨迹查询</h1>
  <p>Cargo Tracking · 运单号 ` + awb + `</p>
  <span class="demo-tag">演示站点，数据为模拟生成</span>
</header>
<main>
  <div class="card">
    <div class="awb">运单号：` + awb + `</div>
    ` + body + `
  </div>
</main>
</body>
</html>`
	return 200, page
}

func errorPage(airlineName string) string {
	return `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>系统繁忙</title></head>
<body style="font-family:sans-serif;text-align:center;padding-top:80px;color:#444">
<h1>系统繁忙</h1>
<p>` + airlineName + ` 查询服务暂时不可用，请稍后重试。</p>
</body></html>`
}
