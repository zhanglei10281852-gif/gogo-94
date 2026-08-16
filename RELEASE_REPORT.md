# Reclaimer release report

## What this is

Reclaimer is an independent, self-contained Go command line model of garbage
collection, built from scratch for this repository. It is a study project; it is not
affiliated with or endorsed by any language runtime, virtual machine, vendor or
research group.

**Reclaimer is a study tool and a teaching model, not a runtime.** It does not
manage real memory and has no allocator, no concurrency and no hardware barriers.
All example scenarios are synthetic.

## Scope

| item                                | value                                                                  |
| ----------------------------------- | ---------------------------------------------------------------------- |
| language                            | Go, standard library only                                              |
| module                              | `Reclaimer`, `go 1.22`                                                 |
| third-party dependencies            | none                                                                   |
| network access at build or run time | none                                                                   |
| packages                            | 11 internal packages plus one command                                  |
| production Go lines                 | 2879 (excluding `_test.go`, blank lines and comment-only lines)        |
| test Go lines                       | 3317                                                                   |
| Go files                            | 23                                                                     |
| container                           | multi-stage `Dockerfile`, `golang:1.22` builder, `scratch` final stage |

## Verification performed

All commands were run on `linux/amd64` (the host toolchain is `go1.26.1
windows/amd64`; the container builds with `golang:1.22` and `GOTOOLCHAIN=local`).

| check                  | command                                                                                 | result                                                          |
| ---------------------- | --------------------------------------------------------------------------------------- | --------------------------------------------------------------- |
| build                  | `go build ./...`                                                                        | pass                                                            |
| vet                    | `go vet ./...`                                                                          | pass                                                            |
| tests                  | `go test ./...`                                                                         | pass, every package                                             |
| formatting             | `gofmt -l internal cmd`                                                                 | empty                                                           |
| container build        | `docker build -t reclaimer:local .`                                                     | pass, including `go vet` and `go test` inside the builder stage |
| offline container run  | `docker run --rm --network none reclaimer:local version`                                | pass                                                            |
| offline end-to-end run | `docker run --rm --network none reclaimer:local run -in /examples/barrier-program.json` | pass, identical output to the host run                          |

## Offline smoke run

Every subcommand was exercised against the example scenarios on the host:

| command                                                       | outcome                                                                                                                                                  | exit code |
| ------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------- | --------- |
| `catalogue`                                                   | 4 collectors, 2 phases, 10 operations                                                                                                                    | 0         |
| `validate -in examples/tree.json`                             | 6 objects, 1 root, census reported                                                                                                                       | 0         |
| `graph -in examples/tree.json`                                | 4 reachable, 2 unreachable, no cycle                                                                                                                     | 0         |
| `collect -in examples/tree.json -collector mark-sweep`        | marked 4, swept 2, reclaimed 104 bytes, shared leaf kept                                                                                                 | 0         |
| `collect -in examples/sharing.json -collector copying`        | 4 evacuated into 4 consecutive slots, the shared buffer forwarded once and referenced 3 times in to-space, 1 abandoned                                   | 0         |
| `collect -in examples/cycle.json -collector refcount`         | the loner freed, the two-object cycle reported as leaked                                                                                                 | 2         |
| `collect -in examples/cycle.json -collector refcount -cycles` | 3 freed including both cycle members, nothing leaked                                                                                                     | 0         |
| `generational -in examples/generations.json -phase minor`     | remembered set `#0`, the young entry kept through it, the unrooted scratch buffer freed                                                                  | 0         |
| `generational -in examples/generations.json -phase major`     | full sweep across both generations, remembered set rebuilt                                                                                               | 0         |
| `finalizers -in examples/finalizer.json`                      | the handle queued, its finalizer run, resurrected as `zombie`                                                                                            | 0         |
| `run -in examples/barrier-program.json`                       | 9 steps, 3 minor and 1 major collection, 1 write barrier hit; the payload survives the minor pass at step 3 and dies only after the registry releases it | 0         |
| `run -in examples/mixed-program.json`                         | 14 steps, 4 minor and 1 major collection, 2 write barrier hits: promotion after two survivals, an unrooted young cycle taken by a minor pass, an old-to-young store recorded, a full collection at the end               | 0         |
| `audit -in examples/tree.json`                                | 2 findings, both unreachable objects                                                                                                                     | 2         |

## Test coverage by area

| package        | what the tests pin down                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| -------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `heap`         | allocation into the lowest free slot and reuse after a free, field lists and clones copied rather than aliased, named roots ordered and deduplicated, breadth first reachability, referrer and reference counts including duplicate fields, shortest paths from a root, cycles reported once from their lowest slot, and `Validate` catching dangling fields, dangling roots, misplaced objects, negative sizes and fields pointing outside the heap                                                                                                                                                                                       |
| `marksweep`    | marking changes nothing and finds exactly the reachable set, sweeping frees everything unmarked, a second cycle is a no-op, mark bits do not survive a cycle, an unrooted cycle is reclaimed while a rooted one survives, pinned objects are kept and explained, the trace records both phases and names how each object was reached, and `Verify` catches a result that contradicts the heap                                                                                                                                                                                                                                              |
| `copying`      | from-space is left untouched, a shared object is forwarded exactly once and referenced the same number of times in to-space, survivors are compacted, evacuation order is breadth first from the roots, roots are carried over to their copies, unreachable objects are abandoned, cycles and self references are preserved under forwarding, nil fields stay nil, metadata is carried over, and `Verify` catches two sources forwarded to one slot                                                                                                                                                                                        |
| `generational` | allocation starts young, a minor pass frees unreachable young objects and never touches the old generation, survivors age and are promoted at the configured age, promotion is idempotent, pinned young objects survive, `RebuildRemembered` finds every old-to-young edge, a store that bypasses the collector is reported by `MissingBarriers` and by `Verify`, a young object held only by a remembered old object survives a minor pass, the remembered set is pruned when the edge goes away, a major pass sweeps both generations and rebuilds the set, collected slots leave the set, and the barrier ignores nil and young holders |
| `refcount`     | counts come from roots plus fields with duplicates counted twice, plain counting frees what it can and cascades through a chain when a root is dropped, a cycle is reported as leaked until the cycle collector runs, a cycle held from outside or reachable from live data is not reclaimed, two independent cycles and a self reference are both handled, pinned objects are never reclaimed, dangling fields in survivors are cleared, and `Verify` catches an occupied slot with no references                                                                                                                                         |
| `finalize`     | registration validation and replacement, discovery queueing an unreachable registered object once and only once, a finalizer without resurrection leaving its object collectable, a resurrecting finalizer making its object reachable again and never being queued a second time, refusal to register an already finalized object, refusal to finalize a freed slot, `Forget` cancelling and dequeueing, and the registry ordered by slot                                                                                                                                                                                                 |
| `scenario`     | the operation list sorted and complete, a sound document validating and building, foreign schemas and bad capacities refused, every object and reference rule checked individually, a cycle built whatever the object order, generation, age, pinning and kind carried over, program steps validated in order so a name may not be used before it is allocated, every program mistake refused with the step named, and strict loading naming the file                                                                                                                                                                                      |
| `machine`      | the remembered set seeded from the initial heap, every operation's record and census, names resolving after allocation and failing after a free, promotion after enough minor collections, notes carried through from the document, the run summary, and each failing operation reporting its step index                                                                                                                                                                                                                                                                                                                                   |
| `report`       | column widths from the widest cell, no trailing padding, every section header of every report, cycles rendered as closed paths, a clean heap reporting nothing, the event table appearing only when tracing, missing barriers named when present, empty slot lists rendered as a dash, and byte-identical renderings                                                                                                                                                                                                                                                                                                                       |
| `strictjson`   | empty documents, misspelled members, second top-level values and trailing content all refused; byte order marks stripped; encoding indented, stable and not HTML-escaped                                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `cli`          | the exit code contract across 0, 1 and 2; unknown commands, flags and surplus arguments; every subcommand against a matching scenario; unknown collectors and phases refused; the promotion age flag overriding the document; reference counting exiting 2 on a leaked cycle and 0 with `-cycles`; `audit` exiting 2 on a heap holding garbage and 0 on a clean one; JSON output for every command; `-out`; byte-identical repeated runs                                                                                                                                                                                                   |

## Known limitations

- The heap is a fixed-size slot table. There is no allocator, no free-list
  coalescing and no notion of alignment or fragmentation beyond "which slots are
  occupied".
- Everything is sequential. There is no concurrent marking, no incremental work and
  no stop-the-world accounting, so the write barrier is modelled as a hook on the
  store path rather than as generated code.
- The generational collector has exactly two generations and promotes by survival
  count. There are no survivor spaces and no aging by size or by region.
- The copying collector allocates a fresh space of the same capacity rather than
  splitting one heap in half, and it does not model the halved usable capacity that
  a real semispace design pays for.
- The reference counting cycle collector uses the reachability of the heap to pick
  its candidate set, which is simpler and stronger than the incremental
  colour-marking scheme a real implementation would need.
- Object sizes are a number carried on the object. Nothing enforces that a field
  count and a size are consistent with each other.
