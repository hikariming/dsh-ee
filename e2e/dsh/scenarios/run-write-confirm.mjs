// 真实 DSH 场景：企业连接的写操作先弹审批卡（#431），「更新到最新版」只靠设备令牌也能查版本（#425）。
import assert from 'node:assert/strict'
import fs from 'node:fs'
import http from 'node:http'
import path from 'node:path'
import { waitFor } from '../lib.mjs'
import { startFakeLlm, textResponse, toolResponse } from '../spikes/fake-llm.mjs'
import {
  command, dshVersion, forTask, makeTurn, npmrcToken, openPage, prepare, repo, save, scenarioEnv, setupDevice, startServer, startWeb, stopProcess, stopWeb, submitTask, toolResults, work,
} from './harness.mjs'

const shots = path.join(repo, 'e2e/shots/write-confirm')
const turn = makeTurn(shots)

// 被写的企业系统：只数真正收到了几次请求
const hits = { read: 0, write: 0 }
const upstream = http.createServer((req, res) => {
  req.method === 'POST' ? hits.write++ : hits.read++
  req.resume().on('end', () => res.writeHead(200, { 'content-type': 'application/json' }).end('{"ok":true}'))
})
await new Promise((resolve) => upstream.listen(0, '127.0.0.1', resolve))
const url = `http://127.0.0.1:${upstream.address().port}`
const openapi = JSON.stringify({
  openapi: '3.0.0', info: { title: 'Tickets' }, paths: { '/tickets': {
    get: { operationId: 'list_tickets', summary: '列工单' },
    post: { operationId: 'create_ticket', summary: '建工单', requestBody: { content: { 'application/json': { schema: { type: 'object', properties: { title: { type: 'string' } } } } } } },
  } },
})

const fake = await startFakeLlm('s9')
const server = await startServer()
let web
let browser
try {
  const { admin, employee } = await prepare(server.base, fake)
  const conn = (await admin.request('POST', '/api/hub', {
    kind: 'connection', slug: 'tickets', delivery: 'auto', spec: { title: '工单系统', type: 'openapi', url, openapi, auth: { type: 'none' } },
  }, 201)).data
  await admin.request('PATCH', `/api/admin/connections/${conn.asset.id}/tools/create_ticket`, { enabled: true }, 204)
  const mode = (value) => admin.request('PUT', '/api/admin/write-confirm', { mode: value }, 200)

  const script = path.join(work, 'setup.sh')
  // 这台机器装了 DSH Desktop 时脚本会优先接 Desktop；场景只测命令行装的 DSH，不碰本机的 Desktop
  const setup = (await (await fetch(`${server.base}/setup.sh`)).text()).replaceAll('/Applications/DeepSeek Harness.app', '/nonexistent/DSH.app')
  fs.writeFileSync(script, setup, { mode: 0o700 })
  const env = { ...scenarioEnv('write-confirm'), LC_ALL: 'zh_CN.UTF-8' }
  await setupDevice(script, env, employee)
  // #378：从本机目录装一个没上架的插件，DSH 头部和企业面板要提醒
  const sideload = path.join(work, 'sideload-demo')
  fs.mkdirSync(sideload, { recursive: true })
  fs.writeFileSync(path.join(sideload, 'package.json'), JSON.stringify({
    name: 'sideload-demo', version: '1.0.0', type: 'module', main: 'index.js', keywords: ['dsh-plugin'],
    exports: { '.': { default: './index.js' } }, dsh: { bundle: { patch: './cordis.patch.yml' } },
  }))
  fs.writeFileSync(path.join(sideload, 'index.js'), "export const name = 'sideload-demo'\nexport function apply() {}\n")
  fs.writeFileSync(path.join(sideload, 'cordis.patch.yml'), "- id: sideload-demo\n  name: 'sideload-demo'\n")
  await command(['plugin', '--profile', 'web', 'add', sideload], { ...env, DSHEE_TOKEN: npmrcToken(env) }, { echo: true })
  web = await startWeb(env, path.join(work, 'write-confirm-web.log'))
  const opened = await openPage(web.url)
  browser = opened.browser
  const page = opened.page
  const create = 'mcp__ee__tickets__create_ticket'
  const args = (title) => ({ body: { title } })
  const allow = page.getByRole('button', { name: 'Allow once', exact: true })
  const last = (result) => toolResults(result.all.at(-1)).at(-1)

  const read = await turn(fake, page, 'W0 read', [toolResponse('mcp__ee__tickets__list_tickets', {}), textResponse('W0 done')], { requests: 2 })
  assert.deepEqual([read.approvals, hits.read, hits.write], [0, 1, 0], '只读工具不弹审批')

  // 审批卡出现时系统还没收到请求；点了同意才执行，而且不再要求去网页确认
  fake.script('W1 approve', [toolResponse(create, args('打印机坏了')), textResponse('W1 done')])
  await submitTask(page, 'W1 approve')
  await waitFor(() => allow.isVisible(), 'W1 审批卡')
  await page.screenshot({ path: path.join(shots, 'approval.png') })
  const card = await page.locator('body').innerText()
  assert.ok(card.includes('工单系统') && card.includes('打印机坏了'), '审批卡要写明系统和参数')
  assert.equal(hits.write, 0, '同意之前系统不该收到请求')
  await allow.click()
  await waitFor(() => forTask(fake, 'W1 approve').length >= 2, 'W1 执行完')
  assert.equal(hits.write, 1)

  fake.script('W2 reject', [toolResponse(create, args('不要建')), textResponse('W2 done')])
  await submitTask(page, 'W2 reject')
  await waitFor(() => allow.isVisible(), 'W2 审批卡')
  await page.getByRole('button', { name: /^(Reject|Deny)$/ }).first().click()
  await waitFor(() => forTask(fake, 'W2 reject').length >= 2, 'W2 拒绝后模型收到结果')
  assert.equal(hits.write, 1, '拒绝后系统不该收到请求')

  await mode('always')
  await page.waitForTimeout(2500) // 等 list_changed 同步
  const always = await turn(fake, page, 'W3 always', [toolResponse(create, args('一律确认')), textResponse('W3 done')], { requests: 2 })
  assert.equal(always.approvals, 0, '一律网页确认时不再弹卡')
  assert.match(last(always), /\/confirm\/\d+/)
  assert.equal(hits.write, 1)

  await mode('off')
  await page.waitForTimeout(2500)
  const off = await turn(fake, page, 'W4 off', [toolResponse(create, args('关掉确认')), textResponse('W4 done')], { requests: 2 })
  assert.deepEqual([off.approvals, hits.write], [0, 2], '关掉确认后直接执行')

  // 无头模式没有审批通道：不管接入插件有没有加载，写操作都不能执行
  await mode('non_dsh')
  fake.script('W5 headless', [toolResponse(create, args('无人值守')), textResponse('W5 done')])
  const run = await command(['headless', '--json', 'W5 headless'], { ...env, DSHEE_TOKEN: npmrcToken(env) }, { allowExit: true })
  fs.writeFileSync(path.join(work, 'headless.log'), run.stdout + run.stderr)
  const headless = forTask(fake, 'W5 headless')
  assert.ok(headless.length >= 2, '无头模式应把没执行的结果交给模型')
  assert.equal(hits.write, 2, '无头模式不该执行写操作')

  // #378：不用手动刷新，头部自己会出现提醒；点开面板能看到是哪个插件
  const header = page.locator('[data-dsh-ee-ui="header"]').first()
  await waitFor(async () => /未审核|unreviewed/.test(await header.innerText()), '头部的未审核插件提醒', 60_000)
  await header.click()
  await waitFor(async () => (await page.locator('[data-dsh-ee-ui="unmanaged-plugins"]').innerText()).includes('sideload-demo'), '企业面板列出未审核插件')
  assert.ok(!(await page.locator('[data-dsh-ee-ui="unmanaged-plugins"]').innerText()).includes('dsh-connect'), '接入插件自己不算私装')
  await page.screenshot({ path: path.join(shots, 'unmanaged.png') })

  // #425：在 DSH 设置页点「更新到最新版」，已是最新时要直说，不能报 401
  await page.getByText('More', { exact: true }).last().click()
  await page.getByText('Settings', { exact: true }).first().click()
  await page.getByText(/^(dsh-ee|Enterprise workspace)$/i).last().click()
  await page.getByRole('button', { name: 'Update to latest', exact: false }).first().click()
  await waitFor(async () => /Already up to date|已是最新/.test(await page.locator('body').innerText()), '「更新到最新版」的结果', 20_000)
  await page.screenshot({ path: path.join(shots, 'update.png') })

  // 插件手里只有设备令牌：拿得到版本，拿不到接入指南的其余内容
  const token = npmrcToken(env)
  const version = await fetch(`${server.base}/api/connect`, { headers: { authorization: `Bearer ${token}` } })
  const info = await version.json()
  assert.equal(version.status, 200, JSON.stringify(info))
  assert.ok(info.ready && info.version && info.tarball_url && !('token_env' in info))

  save('write-confirm', { status: 'pass', dshVersion, hits, headless: toolResults(headless.at(-1)).at(-1), latest: info.version })
} catch (error) {
  fs.writeFileSync(path.join(work, 'model-requests.json'), JSON.stringify(fake.requests.map((r) => r.body), null, 1))
  for (const page of browser?.contexts().flatMap((context) => context.pages()) ?? []) await page.screenshot({ path: path.join(work, 'failure-write-confirm.png'), fullPage: true }).catch(() => {})
  throw error
} finally {
  await browser?.close()
  await stopWeb(web)
  await stopProcess(server.child)
  server.proxy.close()
  upstream.close()
  await fake.close?.()
}
