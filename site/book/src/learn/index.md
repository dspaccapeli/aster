# Learn Aster

This tutorial has three stages. The first one takes about 30 minutes and teaches you enough Aster to write small programs of your own. The other two are there for when you need more.

You need to know how to program in some language. You don't need to know C or Rust. If you already know one of these languages, read [Coming from Go](coming-from-go.md) or [Coming from Rust](coming-from-rust.md) first. They are short.

## 1. Primer: Aster in 30 minutes

Read these pages in order. Type the programs in as you go, and change them to see what happens. The compiler's messages are part of the tutorial, so a program that doesn't compile is not a setback.

| Minutes | Page | Afterwards you can |
| :--- | :--- | :--- |
| 0–3 | [Your first program](first-program.md) | run a program |
| 3–8 | [Describing data](describing-data.md) | model simple data |
| 8–14 | [Ownership](ownership.md) | read and fix the errors that surprise newcomers |
| 14–18 | [When things go wrong](errors.md) | handle failure without exceptions |
| 18–22 | [Traits and generics](traits-and-generics.md) | write code that works for many types |
| 22–26 | [Collections and closures](collections-and-closures.md) | write a small useful program |
| 26–30 | [Threads and tests](threads-and-tests.md) | share work between threads and test it |

## 2. Real programs

For when you build something that you want to keep. Each page stands on its own, so read the ones that you need.

| Page | Afterwards you can |
| :--- | :--- |
| [Packages and project layout](packages.md) | organize a project into packages and files |
| [Numbers, constants and text](numbers-and-text.md) | choose number types, write constants, and take text apart |
| [Files, JSON and other programs](files-and-json.md) | write a command-line tool |
| [Types that sort, compare and look up](your-own-types.md) | sort your own types and use them as keys |
| [Using other people's packages](dependencies.md) | add a dependency and know what you trust |
| [Testing and building](testing-and-building.md) | find mistakes you didn't think of, and release a program |

## 3. Advanced

For when you write a library, or need something that only C has.

| Page | Afterwards you can |
| :--- | :--- |
| [Closures in depth](closures-in-depth.md) | write functions that take and keep closures |
| [Ownership in depth](ownership-in-depth.md) | take values apart, and lend a part of one |
| [Sharing between threads](sharing-between-threads.md) | let threads use the same value safely |
| [Unsafe code](unsafe.md) | manage memory yourself, behind a safe type |
| [Calling C](calling-c.md) | use C code, and libraries from other languages |
