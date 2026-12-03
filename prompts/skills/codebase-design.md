Codebase design vocabulary: deep modules at clean seams. Use these terms exactly; repo standards and the spec take precedence over anything here.

- Module: anything with an interface and an implementation (function, type, package).
- Interface: everything a caller must know: signature, invariants, ordering, error modes, configuration.
- Depth: behaviour a caller or test can exercise per unit of interface. Deep = much behaviour behind a small interface. Shallow = interface nearly as complex as the implementation (avoid).
- Seam: a place where behaviour can change without editing there; the location of an interface. Choosing the seam is its own decision.
- Adapter: a concrete thing satisfying an interface at a seam.

Principles:
- The interface is the test surface: callers and tests cross the same seam. Testing past the interface means the module has the wrong shape.
- Deletion test: if deleting a module makes its complexity vanish it was a pass-through; if the complexity reappears in many callers it earns its keep.
- One adapter is a hypothetical seam, two adapters is a real one. Add a seam only where something actually varies.
- Accept dependencies, do not create them; return results, do not produce side effects; keep the surface small.

Do not ask questions and do not spawn sub-agents: decide from the repository and the context you were given.
