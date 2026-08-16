# Reclaimer

Reclaimer is a self-contained command line model of garbage collection. It reads a
JSON description of an object graph, runs one of four collectors over it, and
reports exactly what was kept, what was reclaimed and why.

The collectors are the classic ones and they are implemented to fail in the ways
the real ones fail: mark and sweep, a two-space copying collector with a
forwarding table, a two-generation collector with a write barrier and a remembered
set, and reference counting with a cycle collector. Finalizers and resurrection are
modelled alongside.

It is written in Go against the standard library only, runs entirely offline, and
is deterministic: roots are visited in name order, fields in index order, and the
same scenario produces byte-identical output on every run.

## Scope and disclaimers

- This is an independent study and engineering-practice project. It is not
  affiliated with, endorsed by, or connected to any language runtime, virtual
  machine, vendor or research group.
- **Reclaimer is a study tool. It is a teaching model, not a runtime.** It does not
  manage real memory, it has no allocator, no concurrency and no barriers in the
  hardware sense. Nothing here should be read as a description of how any
  particular production collector behaves.
- The scenario documents under `examples/` are synthetic. Their sizes, ages and
  object names were chosen to exercise the code.

## Build and test

```
go build ./...
go vet ./...
go test ./...
```

The module targets Go 1.22 and has no third-party dependencies, so
`GOFLAGS=-mod=mod GOPROXY=off go build ./...` works on a machine with no network
access.

## Container

The repository carries a multi-stage `Dockerfile`. The builder stage vets, tests
and compiles a static binary with `CGO_ENABLED=0`, and the final stage is `scratch`
carrying only the binary and the example scenarios.

```
docker build -t reclaimer:local .
docker run --rm --network none reclaimer:local version
docker run --rm --network none reclaimer:local run -in /examples/barrier-program.json
```

## Commands

| command        | what it answers                                                      |
| -------------- | -------------------------------------------------------------------- |
| `validate`     | does this scenario load, and what does it describe?                  |
| `graph`        | what does the object graph look like, and what is reachable?         |
| `collect`      | what does mark-sweep, copying or reference counting do to this heap? |
| `generational` | what does a minor or major collection do, and what is remembered?    |
| `finalizers`   | which objects are finalizable, and what happens when they run?       |
| `run`          | replay the scenario program step by step                             |
| `audit`        | check the heap invariants without collecting anything                |
| `catalogue`    | list the collectors, phases and operations                           |

### Exit codes

The exit code is part of the contract, so the tool is usable in a shell script:

- `0` the command ran and the heap came out consistent.
- `1` the command could not run: bad flags, an unreadable or invalid scenario, an
  unknown collector or phase.
- `2` the command ran and found something wrong: a dangling reference, an
  unreachable object that was not reclaimed, a leaked cycle, or an old object
  pointing into the young generation with no remembered set entry.

### Flags

| flag             | meaning                                                   |
| ---------------- | --------------------------------------------------------- |
| `-in`            | scenario document, required                               |
| `-collector`     | `mark-sweep`, `copying` or `refcount`                     |
| `-phase`         | `minor` or `major` for the generational collector         |
| `-cycles`        | let reference counting run its cycle collector            |
| `-trace`         | record one event per marked and swept object              |
| `-promotion-age` | minor collections an object must survive before promotion |
| `-format`        | `text` (default) or `json`                                |
| `-out`           | write the output to a file instead of standard output     |

## Quick start

```
go run ./cmd/reclaimer catalogue

go run ./cmd/reclaimer graph -in examples/tree.json

go run ./cmd/reclaimer collect -in examples/tree.json -collector mark-sweep -trace

go run ./cmd/reclaimer collect -in examples/sharing.json -collector copying

go run ./cmd/reclaimer collect -in examples/cycle.json -collector refcount
go run ./cmd/reclaimer collect -in examples/cycle.json -collector refcount -cycles

go run ./cmd/reclaimer generational -in examples/generations.json -phase minor

go run ./cmd/reclaimer finalizers -in examples/finalizer.json

go run ./cmd/reclaimer run -in examples/barrier-program.json
```

## Scenario documents

Objects are named rather than numbered, and the names are resolved to slots when
the heap is built. Fields are listed in order and `"nil"` means no reference, so a
document may describe a cycle without ordering its objects.

```json
{
  "schema_version": "reclaimer/v1",
  "label": "an old object holding the only reference to a young one",
  "capacity": 16,
  "promotion_age": 2,
  "objects": [
    {
      "name": "cache",
      "bytes": 64,
      "fields": ["entry"],
      "generation": "old",
      "age": 5
    },
    { "name": "entry", "bytes": 256, "fields": [] }
  ],
  "roots": { "globals": "cache" },
  "program": [
    { "op": "minor", "note": "the entry survives through the remembered set" }
  ]
}
```

A `program` is a list of operations replayed by `reclaimer run`:

| operation         | effect                                                          |
| ----------------- | --------------------------------------------------------------- |
| `allocate`        | allocate a new young object and give it a name                  |
| `store`           | write a reference into a field, running the write barrier       |
| `clear`           | write nil into a field                                          |
| `root` / `unroot` | bind or drop a named root                                       |
| `promote`         | move an object into the old generation                          |
| `finalizer`       | register a named finalizer, optionally with a resurrection root |
| `minor` / `major` | run a generational collection                                   |
| `collect`         | run a full mark and sweep after finalizer discovery             |

Decoding is strict: an unknown member is an error, a second top-level value is an
error, and an empty document is an error. A heap description that silently ignored
a renamed field would build a different graph from the one its author wrote down.

## The collectors

**Mark and sweep.** The two phases are kept strictly apart: marking never frees
anything and sweeping never follows a reference. That makes the one real invariant
checkable, and `Verify` checks it: after a cycle the survivors are exactly the
objects the roots can reach. Mark bits belong to the cycle, not to the object, so
they are allocated fresh each time.

**Copying.** Cheney's algorithm evacuates the reachable objects into a second
space, so the survivors come out in breadth first order compacted into consecutive
slots. The forwarding table is the whole trick: an object already evacuated must be
recognised on the second visit and its existing copy reused, or a shared object
becomes two objects and the program loses the identity it relied on. The source
space is left untouched so the two can be compared afterwards.

**Generational.** A minor collection traces only the young generation, which is
what makes it cheap and also what makes it dangerous: a young object referenced
only from an old object is reachable, but a young trace never visits the old object
to find out. The write barrier exists solely to close that hole. Every store of a
young reference into an old object records the old object in the remembered set,
and a minor collection treats that set as an extra source of roots. Promotion
replays the barrier over the promoted object's fields, and a major collection
rebuilds the set from scratch because a full trace has just proved what points
where. `MissingBarriers` reports old objects that point into the young generation
without an entry, which is the shape of a live object about to be freed.

**Reference counting.** Counting is exact and immediate, and the decrements a death
causes are applied transitively. What counting cannot do is reclaim a cycle, and
the tool shows that plainly: without `-cycles` a cycle is reported as leaked and the
exit code is 2. The cycle collector closes the gap by trial deletion, subtracting
the references internal to the unreachable subgraph and reclaiming whatever has no
external reference left.

**Finalizers.** A finalizer turns "unreachable" into "unreachable, but not yet
collectable". The object survives the cycle that discovered it so its finalizer can
run, and a finalizer carrying a resurrection root makes the object reachable again.
An object is finalized at most once, so a resurrected object that dies a second
time is collected without ceremony.

## Invariants the tool checks

Every collector ships with a `Verify` that states its own contract, and the command
surface turns a failed check into exit code 2:

- No object the roots can reach may be freed.
- Every occupied slot's fields point at an occupied slot or nothing, and every root
  points at an occupied slot.
- A copying collector forwards each reachable object exactly once, preserves the
  reference structure under forwarding, and compacts its survivors.
- A minor collection frees no young object that any root or remembered old object
  can reach, and leaves no old-to-young edge unrecorded.
- After a complete reference counting pass, no unreachable object remains.
- A queued finalizer's object is still there when its finalizer runs.

## Repository layout

```
cmd/reclaimer            entry point
internal/cli             command surface, flags and exit codes
internal/copying         two-space copying collector
internal/finalize        finalizer queue and resurrection
internal/generational    two-generation collector and write barrier
internal/heap            object graph, roots, reachability, invariants
internal/machine         scenario program interpreter
internal/marksweep       mark and sweep
internal/refcount        reference counting and cycle collection
internal/report          deterministic text rendering
internal/scenario        JSON scenario documents
internal/strictjson      the only JSON entry point
examples                 synthetic scenario documents
```

## Licence

No licence is granted. This repository exists for study purposes.
