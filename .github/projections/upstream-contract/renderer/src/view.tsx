import {useMemo} from 'react'
import type {ReactNode} from 'react'
import {createStagedTimeline, current, diffModel, formatValue, isChanged, token} from '@githubnext/projections-sdk/kit'
import type {ChangeClassification, Entity} from '@githubnext/projections-sdk/kit'
import {
  BreakableText,
  ChangeStatus,
  Code,
  ContentView,
  EmptyDomain,
  EntityCard,
  Field,
  Fields,
  Group,
  IdentifierText,
  Inline,
  RelationshipItem,
  RelationshipList,
  Stack,
  Text,
  ValueChange,
} from '@githubnext/projections-sdk/kit/react'
import type {RendererProps, ViewOptions} from '@githubnext/projections-sdk/kit/react'

export const options: ViewOptions = {
  scope: {layout: 'subset'},
  nouns: {
    tool: {singular: 'tool', plural: 'tools'},
    command: {singular: 'command', plural: 'commands'},
    flag: {singular: 'flag', plural: 'flags'},
    'api-method': {singular: 'API method', plural: 'API methods'},
    'block-method': {singular: 'block method', plural: 'block methods'},
    'client-action': {singular: 'client action', plural: 'client actions'},
    script: {singular: 'Lua script', plural: 'Lua scripts'},
    'request-field': {singular: 'field sent', plural: 'fields sent'},
    'response-field': {singular: 'field read', plural: 'fields read'},
    'config-key': {singular: 'sesh.toml key', plural: 'sesh.toml keys'},
    'config-file': false,
    provides: false,
    declares: false,
    passes: false,
    calls: false,
    runs: false,
    invokes: false,
    performs: false,
    sends: false,
    reads: false,
  },
}

type Row = RendererProps['model']['entities'][number]
type LinkRow = RendererProps['model']['relationships'][number]

interface FieldDelta {
  before: unknown
  after: unknown
}

interface Item {
  id: string
  entity: Entity
  row: Row
  mark?: ChangeClassification
  presence: number
  label?: FieldDelta
  kind?: FieldDelta
  fields: Map<string, FieldDelta>
}

interface Link {
  id: string
  key: string
  kind: string
  from: string
  to: string
  row: LinkRow
  mark?: ChangeClassification
  presence: number
}

function useParts(props: RendererProps): {items: Map<string, Item>; links: Link[]} {
  const {model, schedule, progress, diff} = props
  const timeline = useMemo(() => createStagedTimeline(model, schedule), [model, schedule])
  const union = useMemo(() => (diff ? diffModel(model) : undefined), [diff, model])
  const {from, to, mix} = timeline.at(progress)
  return useMemo(() => {
    const items = new Map<string, Item>()
    const links: Link[] = []
    if (union) {
      for (const it of union.entities) {
        const fields = new Map<string, FieldDelta>()
        let label: FieldDelta | undefined
        let kind: FieldDelta | undefined
        for (const f of it.fields) {
          if (f.source === 'data') fields.set(f.key, f)
          else if (f.key === 'label') label = f
          else if (f.key === 'kind') kind = f
        }
        items.set(it.id, {id: it.id, entity: it.entity, row: it.row, mark: it.change, presence: 1, label, kind, fields})
      }
      for (const p of union.relationships) {
        links.push({id: p.id, key: p.key, kind: p.relationship.kind, from: p.from, to: p.to, row: p.row, mark: p.change, presence: 1})
      }
      return {items, links}
    }
    for (const row of model.entities) {
      const entity = current(row, timeline.local(row.id, progress))
      items.set(row.id, {id: row.id, entity, row, presence: timeline.presence(row.id, progress), fields: new Map()})
    }
    const stage = (index: number) => {
      const s = timeline.stages[index]
      return s ? timeline.relationships(s) : []
    }
    const before = stage(from)
    const after = stage(to)
    const inAfter = new Set(after.map(l => l.row.id))
    const inBefore = new Set(before.map(l => l.row.id))
    const add = (l: (typeof after)[number], presence: number) => {
      const rel = current(l.row, timeline.local(l.row.id, progress))
      links.push({id: l.row.id, key: l.row.id, kind: rel.kind, from: l.from, to: l.to, row: l.row, presence})
    }
    for (const l of before) add(l, inAfter.has(l.row.id) ? 1 : 1 - mix)
    for (const l of after) if (!inBefore.has(l.row.id)) add(l, mix)
    return {items, links}
  }, [union, model, timeline, progress, from, to, mix])
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : formatValue(v)
}

function byLabel(a: Item, b: Item) {
  return a.entity.label < b.entity.label ? -1 : a.entity.label > b.entity.label ? 1 : 0
}

export function View(props: RendererProps) {
  const {selectedId, onSelect} = props
  const {items, links} = useParts(props)
  const emphasis = (row: Row | LinkRow) => (isChanged(row) ? props.emphasis(row) : 0)

  const graph = useMemo(() => {
    const out = new Map<string, Map<string, Item[]>>()
    const into = new Map<string, Map<string, Item[]>>()
    const push = (m: Map<string, Map<string, Item[]>>, key: string, kind: string, item: Item) => {
      const byKind = m.get(key) ?? new Map<string, Item[]>()
      const list = byKind.get(kind) ?? []
      if (!list.includes(item)) list.push(item)
      byKind.set(kind, list)
      m.set(key, byKind)
    }
    for (const l of links) {
      const to = items.get(l.to)
      const from = items.get(l.from)
      if (to) push(out, l.from, l.kind, to)
      if (from) push(into, l.to, l.kind, from)
    }
    for (const m of [out, into]) for (const byKind of m.values()) for (const list of byKind.values()) list.sort(byLabel)
    const of = (...kinds: string[]) => [...items.values()].filter(i => kinds.includes(i.entity.kind)).sort(byLabel)
    return {out, into, of}
  }, [items, links])

  const children = (id: string, kind: string, ...kinds: string[]) =>
    (graph.out.get(id)?.get(kind) ?? []).filter(i => !kinds.length || kinds.includes(i.entity.kind))
  const parents = (id: string, kind: string) => graph.into.get(id)?.get(kind) ?? []

  if (!items.size) return <EmptyDomain>sex runs no external tools in this revision.</EmptyDomain>

  const inner = (mark: ChangeClassification | undefined, parent?: Item) =>
    parent?.mark && parent.mark !== 'unchanged' && parent.mark !== 'modified' && parent.mark === mark ? undefined : mark

  // Diff marks exist only in diff mode; a row's status holds the change in every mode.
  const status = (i: {row: Row | LinkRow; mark?: ChangeClassification}) => i.mark ?? (i.row as {status?: string}).status
  const sameAsParent = (item: Item, parent?: Item) => {
    const s = status(item)
    return !!parent && !!s && s !== 'unchanged' && s !== 'modified' && s === status(parent)
  }

  const changedFacts = (item: Item, keys: readonly string[]) => {
    const lines: [string, FieldDelta][] = []
    if (item.kind) lines.push(['kind', item.kind])
    for (const k of keys) {
      const f = item.fields.get(k)
      if (f && (!item.kind || (f.before !== undefined && f.after !== undefined))) lines.push([k, f])
    }
    if (!lines.length) return null
    return (
      <Fields>
        {lines.map(([k, f]) => (
          <Field key={k} name={k}>
            <ValueChange
              variant="text"
              layout="inline"
              font="code"
              before={f.before === undefined ? undefined : str(f.before)}
              after={f.after === undefined ? undefined : str(f.after)}
            />
          </Field>
        ))}
      </Fields>
    )
  }

  const title = (item: Item): ReactNode =>
    item.label ? <ValueChange layout="inline" font="code" before={str(item.label.before)} after={str(item.label.after)} /> : item.entity.label

  // Same change as its card: the word without a second change color, laid over the reserved slot.
  const statusCell = (item: Item, parent?: Item) => {
    const same = sameAsParent(item, parent)
    const shown = emphasis(item.row)
    return (
      <span style={{position: 'relative', display: 'inline-flex'}}>
        <ChangeStatus change={item.row} emphasis={same ? 0 : shown} />
        {same && shown > 0 && (
          <span style={{position: 'absolute', inset: 0, display: 'flex', justifyContent: 'flex-end', alignItems: 'center'}}>
            <Text tone="muted">{String(status(item)).replace(/^./, c => c.toUpperCase())}</Text>
          </span>
        )}
      </span>
    )
  }

  const memberRow = (item: Item, body: ReactNode, keys: readonly string[], parent?: Item) => (
    <RelationshipItem
      key={item.id}
      id={item.id}
      selected={selectedId === item.id}
      onSelect={onSelect}
      mark={inner(item.mark, parent)}
      emphasis={emphasis(item.row)}
      presence={item.presence}
      {...(item.mark && item.mark !== 'unchanged' ? {changeText: item.mark} : {})}
    >
      <Stack gap={1}>
        <div style={{display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', gap: token.space(2)}}>
          {body}
          {statusCell(item, parent)}
        </div>
        {changedFacts(item, keys)}
      </Stack>
    </RelationshipItem>
  )

  const card = (item: Item, kind: string, body: ReactNode, subtitle?: ReactNode, subtitleFont?: 'code' | 'text') => (
    <EntityCard
      key={item.id}
      id={item.id}
      kind={kind}
      label={title(item)}
      titleFont="code"
      subtitle={subtitle}
      subtitleFont={subtitleFont}
      selected={selectedId === item.id}
      onSelect={onSelect}
      change={item.row}
      emphasis={emphasis(item.row)}
      mark={item.mark}
      presence={item.presence}
    >
      {body}
    </EntityCard>
  )

  const flagRows = (flags: Item[], parent?: Item) =>
    flags.length > 0 && (
      <RelationshipList label="Flags">
        {flags.map(f => {
          const value = f.entity.data?.value
          return memberRow(
            f,
            <Inline gap={1} align="baseline">
              <Code>{f.entity.label}</Code>
              {value !== undefined && <Code>{str(value)}</Code>}
            </Inline>,
            ['value'],
            parent,
          )
        })}
      </RelationshipList>
    )

  const fieldRows = (label: string, fields: Item[], parent?: Item) =>
    fields.length > 0 && (
      <RelationshipList label={label}>
        {fields.map(f => {
          const type = f.entity.data?.type
          return memberRow(
            f,
            <Inline gap={1} align="baseline">
              <Text variant="code">
                <BreakableText text={f.entity.label} />
              </Text>
              {type !== undefined && <Code>{str(type)}</Code>}
            </Inline>,
            ['type'],
            parent,
          )
        })}
      </RelationshipList>
    )

  const linkRow = (l: Link, parent: Item, body: ReactNode) => (
    <RelationshipItem
      key={l.key}
      id={l.id}
      selected={selectedId === l.id}
      onSelect={onSelect}
      mark={inner(l.mark, parent)}
      emphasis={emphasis(l.row)}
      presence={l.presence}
      {...(l.mark && l.mark !== 'unchanged' ? {changeText: l.mark} : {})}
    >
      {body}
    </RelationshipItem>
  )

  const scriptRows = (cmd: Item) => {
    const rows = links.filter(l => l.kind === 'runs' && l.from === cmd.id)
    return (
      rows.length > 0 && (
        <RelationshipList label="Runs">
          {rows.map(l =>
            linkRow(
              l,
              cmd,
              <Inline gap={1} align="baseline">
                <Text tone="muted">Lua script</Text>
                <Code>{items.get(l.to)?.entity.label ?? l.to}</Code>
              </Inline>,
            ),
          )}
        </RelationshipList>
      )
    )
  }

  // Global flags a command passes are relationships: the flag itself sits on the tool's card.
  const globalRows = (tool: Item, cmd: Item) => {
    const global = new Set(children(tool.id, 'declares').map(f => f.id))
    const rows = links.filter(l => l.kind === 'passes' && l.from === cmd.id && global.has(l.to))
    return (
      rows.length > 0 && (
        <RelationshipList label="Global flags">
          {rows.map(l => {
            const f = items.get(l.to)
            const value = f?.entity.data?.value
            return linkRow(
              l,
              cmd,
              <Inline gap={1} align="baseline">
                <Code>{f?.entity.label ?? l.to}</Code>
                {value !== undefined && <Code>{str(value)}</Code>}
              </Inline>,
            )
          })}
        </RelationshipList>
      )
    )
  }

  // Commands group by their tool's name, so a changed command shows without its unchanged tool.
  const toolNames = [...new Set([...graph.of('tool').map(t => t.entity.label), ...graph.of('command').map(c => str(c.entity.data?.tool ?? ''))])].sort()
  const commandColumn = (
    <Group title="Commands" icon="command">
      <Stack gap={3}>
        {toolNames.flatMap(name => {
          const t = items.get(`tool:${name}`)
          const commands = graph.of('command').filter(c => c.entity.data?.tool === name)
          return [
            t && card(t, 'Tool', flagRows(children(t.id, 'declares'), t) || <Text tone="muted">No global flags</Text>),
            ...commands.map(c =>
              card(
                c,
                `${name} command`,
                <Stack gap={2}>
                  {t && globalRows(t, c)}
                  {flagRows(children(c.id, 'declares'), c)}
                  {scriptRows(c)}
                  {fieldRows('Reads output', children(c.id, 'reads'), c)}
                </Stack>,
              ),
            ),
          ]
        })}
      </Stack>
    </Group>
  )

  const callers = (m: Item) => {
    const names = parents(m.id, 'calls').map(c => (c.entity.kind === 'script' ? c.entity.label : 'Go'))
    return names.length ? <IdentifierText text={`from ${[...new Set(names)].join(', ')}`} /> : undefined
  }

  const apiCard = (m: Item): ReactNode => {
    const subs = children(m.id, 'invokes')
    const actions = children(m.id, 'performs')
    return [
      card(
        m,
        'API method',
        <Stack gap={2}>
          {fieldRows('Sends', children(m.id, 'sends'), m)}
          {fieldRows('Reads', children(m.id, 'reads'), m)}
        </Stack>,
        callers(m),
      ),
      ...subs.map(s =>
        card(
          s,
          'Block method',
          <Stack gap={2}>
            {changedFacts(s, ['via'])}
            {fieldRows('Reads', children(s.id, 'reads'), s)}
          </Stack>,
          `via ${m.entity.label}`,
          'code',
        ),
      ),
      ...actions.map(a => card(a, 'Client action', fieldRows('Sends', children(a.id, 'sends'), a), `via ${m.entity.label}`, 'code')),
    ]
  }

  const methods = graph.of('api-method')
  const apiColumn = methods.length > 0 && (
    <Group title="Rex API" icon="route">
      <Stack gap={3}>{methods.flatMap(m => apiCard(m))}</Stack>
    </Group>
  )

  const outputs = graph.of('script').filter(c => children(c.id, 'reads').length > 0)
  const configs = graph.of('config-file')
  const outputColumn = (outputs.length > 0 || configs.length > 0) && (
    <Group title="Output and config" icon="schema">
      <Stack gap={3}>
        {outputs.map(o =>
          card(
            o,
            'Lua script output',
            fieldRows('Reads', children(o.id, 'reads'), o),
            str(o.entity.data?.path ?? ''),
            'code',
          ),
        )}
        {configs.map(c => card(c, 'Config file', fieldRows('Keys', children(c.id, 'reads'), c)))}
      </Stack>
    </Group>
  )

  return (
    <ContentView>
      <div
        data-projections-content
        style={{
          display: 'grid',
          gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 22rem), 1fr))',
          alignItems: 'start',
          gap: token.space(4),
        }}
      >
        {commandColumn}
        {apiColumn}
        {outputColumn}
      </div>
    </ContentView>
  )
}
