# Sample document

This file has one of every kind of problem Ferret finds. Run it with:

```bash
ferret -offline examples/sample.md
```

## Working links

- A file next to this one: [settings example](.ferret.json)
- A heading in this file: [jump to broken links](#broken-links)
- A heading in another file: [the README's install section](../README.md#install)

## Broken links

- A file that does not exist: [setup guide](setup.md)
- A heading that does not exist: [jump to FAQ](#faq)
- A heading in another file that does not exist: [README FAQ](../README.md#faq)
- A reference with no definition: [the spec][spec-link]
- Wrong letter case, which works on a Mac and breaks on GitHub: [readme](../Readme.md)

`[links in code](are-ignored.md)` and so is this:

```
[nope](nope.md) https://nope.invalid
```
