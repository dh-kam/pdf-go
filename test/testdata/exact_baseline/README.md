# Exact render baselines

Reference PNGs for `TestCLI_PDFRender_ExactBaseline` (`PDF_RUN_EXACT_BASELINE=1`).

Each file is page 1 of the matching `test/testdata/sample-files` PDF rendered by
Poppler 26.01.0 and verified pixel-identical to `pdfrender` at its default 72 dpi:

```bash
pdftoppm -r 72 -png -aa yes -aaVector yes -cropbox -f 1 -l 1 <pdf> <out-prefix>
```

They live outside the git-ignored `test/testdata/output/` directory, which the
integration tests overwrite with their own renders.
