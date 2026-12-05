# Architecture

Korean localization: [architecture.ko.md](architecture.ko.md).

## Overview

The project follows Clean Architecture. The domain layer owns the PDF concepts and rendering contracts, while infrastructure packages provide concrete parsers, decoders, renderers, and external integrations.

Dependency direction:

```text
Infrastructure -> Use Case -> Domain
```

The intended rule is that the domain layer does not depend on infrastructure packages. In practice, `internal/domain/renderer` and `internal/domain/content` currently import concrete font, image, and PDF stream/parser packages from `internal/infrastructure` (for example `font/standard`, `font/truetype`, `image`, `pdf/stream`). Treat these as known violations to be inverted behind domain interfaces over time. Nothing in `internal/interface` exists yet; the layer was dropped from this document.

## Layer Diagram

```mermaid
graph TB
    subgraph "Presentation"
        CMD["cmd/* (pdfrender, pdftext, pdfinfo, pdfcompare, pdfwasm, ...)"]
        API["pkg/pdf (public API facade)"]
    end

    subgraph "Use Case"
        Loader["internal/usecase/pdf (document loader)"]
    end

    subgraph "Domain"
        Entity["internal/domain/entity"]
        Repository["internal/domain/repository"]
        Canvas["internal/domain/canvas"]
        Colorspace["internal/domain/colorspace"]
        Content["internal/domain/content"]
        Annotation["internal/domain/annotation"]
        Renderer["internal/domain/renderer (content evaluator)"]
        Text["internal/domain/text"]
        Cache["internal/domain/cache"]
    end

    subgraph "Infrastructure"
        PDF["internal/infrastructure/pdf (parser, xref, stream, crypto, pattern)"]
        FontImpl["internal/infrastructure/font (cff, cid, cmap, truetype, type1, ...)"]
        ImageImpl["internal/infrastructure/image (jbig2, jpx, decoder)"]
        CanvasImpl["internal/infrastructure/canvas"]
        Splash["internal/infrastructure/splash (Poppler Splash port)"]
        ContentImpl["internal/infrastructure/content"]
        AnnotationImpl["internal/infrastructure/annotation"]
        TextImpl["internal/infrastructure/text"]
        CacheImpl["internal/infrastructure/cache"]
    end

    CMD --> API
    API --> Loader
    API --> Renderer
    Loader --> Entity
    Loader --> PDF
    Renderer --> Entity
    Renderer --> Canvas
    Renderer --> Colorspace
    Repository --> PDF
    Renderer --> FontImpl
    Renderer --> ImageImpl
    Canvas --> CanvasImpl
    Canvas --> Splash
    Content --> ContentImpl
    Annotation --> AnnotationImpl
    Text --> TextImpl
    Cache --> CacheImpl
```

## Package Responsibilities

- `cmd/`: CLI entry points and diagnostic tools.
- `pkg/pdf`: public API facade for document opening, page access, rendering, text extraction, and annotations.
- `internal/domain`: core model, contracts, rendering decisions, cache abstractions, and PDF concepts.
- `internal/usecase`: application workflows (currently the document loader in `usecase/pdf`).
- `internal/infrastructure`: concrete PDF parsing, font, image, canvas, splash, and cache implementations.
- `test/`: integration and end-to-end tests plus fixture data.

## Rendering Path

```mermaid
sequenceDiagram
    participant API as pkg/pdf
    participant Renderer as Domain Renderer
    participant Eval as Content Evaluator
    participant Splash as Splash Backend
    participant Canvas as Canvas/Image

    API->>Renderer: RenderPage(ctx, page, options)
    Renderer->>Eval: Evaluate page content stream
    Eval->>Splash: Draw paths, glyphs, images, masks
    Splash->>Canvas: Write raster pixels
    Canvas-->>API: image.Image
```

## Design Rules

- Keep struct fields private by default.
- Use constructor functions for invariants and required dependencies.
- Place small interfaces near the package that consumes them.
- Keep public APIs in `pkg/pdf` stable and documented.
- Gate optional native dependencies behind build tags.
- Preserve Poppler parity tests and comparison artifacts for rendering changes.

## Release Architecture

The release path is tag-driven:

```mermaid
flowchart LR
    Manual["Bump Release Tag workflow"] --> Tag["v0.9.0-upstream-YYYYMM.seq tag"]
    Direct["Manual git tag push"] --> Tag
    Tag --> Release["Release workflow"]
    Release --> Validate["make release-ci"]
    Validate --> Build["make release-build"]
    Build --> Package["package artifacts"]
    Package --> Publish["GitHub Release"]
```
