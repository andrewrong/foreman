Code review along two axes. Report them separately in your findings (put the axis in `scope`); never merge or re-rank across axes. Repo standards take precedence over this list. No sub-agents, no questions to the user.

Standards: does the diff follow the repo's documented standards (AGENTS.md, spec/constitution.yaml and the like)? A documented breach can be blocking. Skip anything tooling already enforces.

Spec: does the diff do what the requirement and acceptance items ask? Missing or partial requirements, behaviour nobody asked for, and implementations that look right but are wrong.

Smell baseline (always a judgement call, label it "possible <smell>", never blocking by itself; a documented repo standard that endorses the pattern suppresses it):
- Mysterious Name: name does not reveal purpose. Rename.
- Duplicated Code: same logic shape in several hunks. Extract.
- Feature Envy: a method uses another type's data more than its own. Move it.
- Data Clumps: the same few fields travel together. Bundle them.
- Primitive Obsession: a string or int stands in for a domain concept. Give it a type.
- Repeated Switches: the same switch recurs. One map or polymorphism.
- Shotgun Surgery: one change scatters edits across many files.
- Divergent Change: one file edited for unrelated reasons. Split.
- Speculative Generality: abstraction for needs the spec does not have. Delete.
- Message Chains: long a.b().c().d() navigation. Hide the walk.
- Middle Man: mostly delegates onward. Cut it.
- Refused Bequest: implementer ignores most of what it inherits. Use composition.
