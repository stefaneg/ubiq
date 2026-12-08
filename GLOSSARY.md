# ubiq

ubiq reads the **Domain Model** a repository keeps as Markdown, renders it as one page, answers what its words mean,
and reports where its language is unclear or broken. Served, it also lets a **Person**'s **Agent** make **Changes** to
it.

## Language

### Domain model

**Domain Model**:
All of a repository's **Glossaries**, its **Context Map**, and its **ADRs**, read together.
_Avoid_: model, ubiquitous language, glossary

**Context**:
An area of the system in which each **Term** has one meaning. Each Context has exactly one **Glossary**.
_Avoid_: bounded context, module, glossary file

**Glossary**:
The written language of one **Context**: a short description of the **Context** and its **Terms**, which may be
grouped into **Clusters**.
_Avoid_: dictionary, vocabulary file

**Context Map**:
The document that lists a repository's **Contexts** and where each one's **Glossary** lives.
_Avoid_: glossary map, index

**Context Relationship**:
A **Statement** that names two or more **Contexts**.
_Avoid_: integration, dependency

**ADR**:
A short record of one hard-to-reverse decision and the reason for it.
_Avoid_: decision record, decision doc

### Glossary contents

**Term**:
A word or phrase a **Glossary** defines, with its definition and any **Avoided Words**.
_Avoid_: entry, word

**Avoided Word**:
A word that a **Term** rules out in favour of itself.
_Avoid_: synonym, alias, redirect

**Cluster**:
A named group of **Terms** under one subheading of a **Glossary**.
_Avoid_: group, section, category

**Statement**:
A paragraph, bullet, table row or quote of a **Glossary** or the **Context Map** that defines no **Term**, labelled by
the headings above it.
_Avoid_: passage

**Reference**:
A mention of a **Term** by its exact name, in bold or capitalised, in another **Term**'s definition or in a
**Statement**.
_Avoid_: link

**Co-mention**:
Two **Terms** that one **Statement** mentions, or that it and the heading just above it mention.
_Avoid_: association, related term

### Tools

**Lookup**:
A search of a **Domain Model** for the **Terms** a word names or avoids, else for those the parts of a compound word
name or avoid, else for the **Terms** that mention it.
_Avoid_: search, query, find

**Vocabulary Check**:
A comparison of a text with the **Terms** of a **Domain Model**, which lists the **Terms** and **Avoided Words** the
text uses, and its **Candidate Phrases**.
_Avoid_: check, lint, spellcheck

**Candidate Phrase**:
A run of two or more capitalised words in the text of a **Vocabulary Check** that matches no **Term**. It is either a
missing **Term** or a word to replace with an existing one.
_Avoid_: capitalised phrase, unknown word

**Health Check**:
An application of every **Health Rule** to a **Domain Model**, which reports each **Finding**.
_Avoid_: check, lint, validation

**Health Rule**:
One test of a **Glossary**'s quality: **Long Definition**, **Orphan**, **Unmapped Name**, or **Unresolved Phrase**.
_Avoid_: lint rule, check

**Finding**:
One **Term** or phrase that a **Health Check** reports because it breaks a **Health Rule**.
_Avoid_: issue, warning, error

**Long Definition**:
A **Term** whose definition runs longer than two sentences.
_Avoid_: verbose term

**Orphan**:
A **Term** that has no **Reference**.
_Avoid_: unused term, dead term

**Unmapped Name**:
A name that two **Contexts** both define as a **Term**, where no heading has **Statements** under it that mention
the name and name both **Contexts**.
_Avoid_: duplicate term

**Unresolved Phrase**:
A bold phrase that names neither a **Term** nor a **Context**, or a name in a bold label such as "Ordering →
Billing" that names no **Context**.
_Avoid_: broken link, dangling reference

### Serving

**Server**:
The long-running ubiq process that serves the page and the MCP tools for one repository.
_Avoid_: served ubiq, service, web server, daemon

**Deployment**:
One **Server**, the **Identity Provider** it trusts, and the repository it serves.
_Avoid_: instance, installation, environment

### People

**Identity Provider**:
The external OpenID Connect provider a **Deployment** trusts to say who a person is.
_Avoid_: IdP, SSO, login provider

**Person**:
A human ubiq acts for: through a **Server**, one the **Identity Provider** has identified; otherwise, whoever holds
the working tree. Everything a **Server** does, it does for a Person.
_Avoid_: user, account, principal

**Agent**:
An MCP client acting for a **Person**: it asks for a **Lookup**, a **Vocabulary Check** or a **Health Check**, and
makes **Changes** for a **Writer**.
_Avoid_: client, bot

**Reader**:
A **Person** the **Identity Provider** admits, who may read the **Domain Model** through the **Server**.
_Avoid_: viewer, guest, visitor

**Writer**:
A **Person** whose identity satisfies the **Deployment**'s **Writer Rule**, who may make **Changes** up to the
**Batch Limit**. Every other **Person** is a **Reader**.
_Avoid_: editor, contributor, author

**Writer Rule**:
The claim name and accepted values a **Deployment** configures to tell a **Writer** from a **Reader**, or `*` alone
to make every **Person** a **Writer**.
_Avoid_: allowlist, ACL, permission, role mapping

### Changes

**Change**:
One accepted write to the **Domain Model** that an **Agent** makes for a **Person**, recorded as one commit.
_Avoid_: edit, write, revision, update

**Default Branch**:
The branch of the repository that every **Batch** is merged into, and that every **Person** can read.
_Avoid_: main, master, trunk

**Batch**:
One **Person**'s **Changes** on that **Person**'s own branch that a **Maintainer** has not yet merged into the
**Default Branch**. A **Person** whose every **Change** is merged has no Batch.
_Avoid_: round, change set, pending changes, outstanding changes

**Batch Limit**:
The most **Terms** and **ADRs** a **Deployment** lets one **Batch** change before it refuses that **Writer**'s next
**Change**.
_Avoid_: cap, quota, rate limit

**Maintainer**:
A **Person** who commits to the **Default Branch** directly, and so is the one who merges each **Batch** into it.
The repository, not ubiq, decides who that is.
_Avoid_: admin, owner, reviewer

**View**:
What one **Person** reads through the **Server**: the **Default Branch** alone, or a **Writer**'s own **Batch** on
top of it.
_Avoid_: snapshot, read branch

## Relationships

- A **Lookup** of a **Term** gives its **References** both ways, its **Co-mentions**, and the **Statements** that
  mention it.
- The **Statements** under one heading that mention a name and name both **Contexts** that define it, typically
  **Context Relationships**, keep it from being an **Unmapped Name**.
- A **Server** shows each **Person** their **View**: a **Writer** with a **Batch** reads it on top, so their
  **Lookup** sees their own **Changes** before a **Maintainer** has merged them; a **Reader** reads the **Default
  Branch** alone, as does a **Writer** with no **Batch**. On the page, a **Writer** with a **Batch** may choose the
  **Default Branch** alone, and may see how their **Batch** differs from it.
