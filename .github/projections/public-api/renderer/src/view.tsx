import {useMemo} from 'react'
import type {ReactNode} from 'react'
import {countFact, createStagedTimeline, current, diffModel, formatValue, isChanged, token} from '@githubnext/projections-sdk/kit'
import type {ChangeClassification, Entity} from '@githubnext/projections-sdk/kit'
import {
  ChangeStatus,
  Code,
  ContentView,
  EmptyDomain,
  EntityCard,
  Field,
  Fields,
  Group,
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
  facts: ({model}) => [
    countFact(model.entities, {
      id: 'contract-breaks',
      noun: {singular: 'plugin contract break', plural: 'plugin contract breaks'},
      description: 'Commands, flags or JSON fields the Rex plugin uses that sex does not declare.',
      key: item => (item.kind.startsWith('unknown-') ? item.id : undefined),
      tone: 'removed',
    }),
  ],
  nouns: {
    command: {singular: 'command', plural: 'commands'},
    flag: {singular: 'flag', plural: 'flags'},
    'json-field': {singular: 'JSON field', plural: 'JSON fields'},
    action: {singular: 'plugin action', plural: 'plugin actions'},
    option: {singular: 'setup option', plural: 'setup options'},
    loader: false,
    plugin: false,
    'unknown-command': false,
    'unknown-flag': false,
    'unknown-field': false,
    runs: false,
    passes: {singular: 'flag passed', plural: 'flags passed'},
    reads: {singular: 'field read', plural: 'fields read'},
    configures: false,
    declares: false,
    outputs: false,
    subcommand: false,
    registers: false,
    loads: false,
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

interface Parts {
  items: Map<string, Item>
  links: Link[]
}

function useParts(props: RendererProps): Parts {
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

// Flag and field IDs end in their name: "flag:sex list --json", "field:sex list .name".
function ownerPath(item: Item): string {
  const command = item.entity.data?.command
  if (typeof command === 'string') return command
  const body = item.id.slice(item.id.indexOf(':') + 1)
  const cut = item.entity.kind.endsWith('field') ? body.lastIndexOf(' .') : body.lastIndexOf(' -')
  return cut > 0 ? body.slice(0, cut) : body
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

  const view = useMemo(() => {
    const of = (...kinds: string[]) => [...items.values()].filter(i => kinds.includes(i.entity.kind)).sort(byLabel)
    const commandPaths = new Set<string>()
    for (const c of of('command', 'unknown-command')) commandPaths.add(c.entity.label)
    const flagsBy = new Map<string, Item[]>()
    for (const f of of('flag', 'unknown-flag')) {
      const path = ownerPath(f)
      commandPaths.add(path)
      flagsBy.set(path, [...(flagsBy.get(path) ?? []), f])
    }
    const fieldsBy = new Map<string, Item[]>()
    for (const f of of('json-field', 'unknown-field')) {
      const path = ownerPath(f)
      fieldsBy.set(path, [...(fieldsBy.get(path) ?? []), f])
    }
    const linksBy = new Map<string, Link[]>()
    const used = new Set<string>()
    for (const l of links) {
      if (l.kind === 'passes' || l.kind === 'reads') used.add(l.to)
      const owner = l.kind === 'configures' ? l.to : l.from
      linksBy.set(owner, [...(linksBy.get(owner) ?? []), l])
    }
    const commands = new Map(of('command', 'unknown-command').map(c => [c.entity.label, c]))
    return {
      loader: of('loader'),
      plugin: of('plugin'),
      options: of('option'),
      actions: of('action'),
      commandPaths: [...commandPaths].sort(),
      commands,
      flagsBy,
      fieldsBy,
      outputPaths: [...fieldsBy.keys()].sort(),
      linksBy,
      used,
    }
  }, [items, links])

  if (!items.size) return <EmptyDomain>This revision has no public API.</EmptyDomain>

  const inner = (mark: ChangeClassification | undefined, parent?: Item) =>
    parent?.mark && parent.mark !== 'unchanged' && parent.mark !== 'modified' && parent.mark === mark ? undefined : mark

  const linkRows = (owner: string) => {
    const parent = items.get(owner)
    const order = ['loads', 'runs', 'passes', 'reads', 'configures']
    const rows = [...(view.linksBy.get(owner) ?? [])].sort(
      (a, b) => order.indexOf(a.kind) - order.indexOf(b.kind) || (a.key < b.key ? -1 : 1),
    )
    if (!rows.length) return null
    return (
      <RelationshipList label="Calls">
        {rows.map(l => {
          const target = items.get(l.kind === 'configures' ? l.from : l.to)
          const name = target?.entity.label ?? l.to
          const owner = target && /flag|field/.test(target.entity.kind) ? ownerPath(target) : undefined
          return (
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
              <Inline gap={1} align="baseline">
                <Text tone="muted">{l.kind === 'configures' ? 'option' : l.kind}</Text>
                <Code>{name}</Code>
                {owner && <Text tone="muted">on {owner}</Text>}
              </Inline>
            </RelationshipItem>
          )
        })}
      </RelationshipList>
    )
  }

  // A kind change (declared -> undeclared) replaces the data wholesale: show it, not each vanished field.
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

  const memberRow = (item: Item, body: ReactNode, keys: readonly string[], parent?: Item) => {
    const facts = changedFacts(item, keys)
    return (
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
            <ChangeStatus change={item.row} emphasis={emphasis(item.row)} />
          </div>
          {facts}
        </Stack>
      </RelationshipItem>
    )
  }

  const flagRow = (f: Item, parent?: Item) => {
    const d = f.entity.data ?? {}
    const notes = [d.persistent ? 'global' : '', d.hidden ? 'hidden' : '', str(d.usage ?? '')].filter(Boolean).join(' · ')
    return memberRow(
      f,
      <Inline gap={1} align="baseline">
        <Code>{f.entity.label}</Code>
        {f.entity.kind === 'unknown-flag' ? (
          <Text tone="flag">not declared by sex</Text>
        ) : view.used.has(f.id) ? (
          <Text tone="flag">plugin</Text>
        ) : null}
        {notes && <Text tone="muted">{notes}</Text>}
      </Inline>,
      ['shorthand', 'type', 'default', 'usage', 'hidden', 'persistent'],
      parent,
    )
  }

  const fieldRow = (f: Item) => {
    const d = f.entity.data ?? {}
    const notes = [str(d.type ?? ''), d.omitempty ? 'optional' : ''].filter(Boolean).join(' · ')
    return memberRow(
      f,
      <Inline gap={1} align="baseline">
        <Code>{f.entity.label}</Code>
        {f.entity.kind === 'unknown-field' ? (
          <Text tone="flag">not output by sex</Text>
        ) : view.used.has(f.id) ? (
          <Text tone="flag">plugin</Text>
        ) : null}
        {notes && <Text tone="muted">{notes}</Text>}
      </Inline>,
      ['type', 'omitempty', 'struct'],
    )
  }

  const card = (item: Item, kind: string, body: ReactNode, extra?: {subtitle?: ReactNode; subtitleFont?: 'code' | 'text'; titleFont?: 'code' | 'text'}) => (
    <EntityCard
      key={item.id}
      id={item.id}
      kind={kind}
      label={title(item)}
      titleFont={extra?.titleFont ?? 'code'}
      subtitle={extra?.subtitle}
      subtitleFont={extra?.subtitleFont}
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

  const optionRows = view.options.length > 0 && (
    <RelationshipList label="Setup options">
      {view.options.map(o => {
        const def = o.entity.data?.default
        return memberRow(
          o,
          <Inline gap={1} align="baseline">
            <Code>{o.entity.label}</Code>
            {def !== undefined && <Text tone="muted">default</Text>}
            {def !== undefined && <Code>{str(def)}</Code>}
          </Inline>,
          ['default'],
          view.plugin[0],
        )
      })}
    </RelationshipList>
  )

  const pluginColumn = (
    <Group title="Rex plugin" icon="plugin">
      <Stack gap={3}>
        {view.loader.map(l =>
          card(l, 'Loader', <Stack gap={2}>{changedFacts(l, ['path'])}{linkRows(l.id)}</Stack>, {
            subtitle: str(l.entity.data?.path ?? ''),
            subtitleFont: 'code',
          }),
        )}
        {view.plugin.map(p =>
          card(p, 'Plugin', <Stack gap={2}>{changedFacts(p, ['path'])}{optionRows}</Stack>, {
            subtitle: str(p.entity.data?.path ?? ''),
            subtitleFont: 'code',
            titleFont: 'text',
          }),
        )}
        {!view.plugin.length && optionRows}
        {view.actions.map(a => {
          const d = a.entity.data ?? {}
          return card(a, 'Action', <Stack gap={2}>{changedFacts(a, ['title', 'category', 'keywords'])}{linkRows(a.id)}</Stack>, {
            subtitle: str(d.title ?? ''),
          })
        })}
      </Stack>
    </Group>
  )

  const commandBody = (path: string) => {
    const c = view.commands.get(path)
    const flags = view.flagsBy.get(path) ?? []
    const aliases = Array.isArray(c?.entity.data?.aliases) ? (c.entity.data.aliases as string[]) : []
    return (
      <Stack gap={2}>
        {c && aliases.length > 0 && !c.fields.has('aliases') && (
          <Fields>
            <Field name="aliases">{aliases.join(', ')}</Field>
          </Fields>
        )}
        {c && changedFacts(c, ['use', 'aliases', 'short', 'hidden'])}
        {flags.length > 0 && <RelationshipList label="Flags">{flags.map(f => flagRow(f, c))}</RelationshipList>}
      </Stack>
    )
  }

  const commandColumn = (
    <Group title="Commands" icon="command">
      <Stack gap={3}>
        {view.commandPaths.map(path => {
          const c = view.commands.get(path)
          if (c) {
            const kind = c.entity.kind === 'unknown-command' ? 'Undeclared command' : c.entity.data?.hidden ? 'Hidden command' : 'Command'
            return card(c, kind, commandBody(path), {subtitle: str(c.entity.data?.short ?? '')})
          }
          return (
            <Group key={path} title={path} titleFont="code" level={3}>
              {commandBody(path)}
            </Group>
          )
        })}
      </Stack>
    </Group>
  )

  const outputColumn = view.outputPaths.length > 0 && (
    <Group title="JSON output" icon="schema">
      <Stack gap={3}>
        {view.outputPaths.map(path => (
          <Group key={path} title={`${path} --json`} titleFont="code" level={3}>
            <RelationshipList label="Fields">{(view.fieldsBy.get(path) ?? []).map(fieldRow)}</RelationshipList>
          </Group>
        ))}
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
        {pluginColumn}
        {commandColumn}
        {outputColumn}
      </div>
    </ContentView>
  )
}
