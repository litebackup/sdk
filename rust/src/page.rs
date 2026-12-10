//! One page of a listing, and the stream that reads every page.

use std::collections::VecDeque;

use futures_core::Stream;

use crate::error::Result;
use crate::options::option_setters;

/// One page of a listing: [`Backups::page`](crate::Backups::page),
/// [`Databases::page`](crate::Databases::page),
/// [`Databases::versions_page`](crate::Databases::versions_page), and
/// [`Events::page`](crate::Events::page). Pass `next_cursor` as
/// [`PageOptions::cursor`] to read the next page; it is none on the last.
/// An event page always has one, because the log has no last page.
#[derive(Debug, Clone, PartialEq, Eq)]
#[non_exhaustive]
pub struct Page<T> {
    /// The page's items, in the listing's order.
    pub items: Vec<T>,
    /// The cursor of the next page, an opaque string, or none on the last
    /// page.
    pub next_cursor: Option<String>,
}

impl<T> Page<T> {
    pub(crate) fn new(items: Vec<T>, next_cursor: Option<String>) -> Self {
        Self { items, next_cursor: next_cursor.filter(|cursor| !cursor.is_empty()) }
    }
}

/// Selects one page of a listing.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
#[non_exhaustive]
pub struct PageOptions {
    /// The previous page's `next_cursor`; the first page when unset.
    pub cursor: Option<String>,
    /// Reads at most this many, from 1 to 1000; 100 when unset.
    pub limit: Option<u32>,
}

option_setters!(PageOptions {
    cursor: impl Into<String> => Some(cursor.into()),
    limit: u32 => Some(limit),
});

/// Where a stream of pages is: the next page's cursor (`None` for the
/// first page), whether the last page was read, and the items not yet
/// yielded.
struct PagesState<T, F> {
    read_page: F,
    cursor: Option<String>,
    done: bool,
    buffered: VecDeque<T>,
}

/// Every item of a listing, reading a page with `read_page`, from the cursor
/// it gets, as the stream is read. The stream ends after the last page, one
/// whose next cursor is none or the cursor it was read with, so a daemon that
/// repeats a cursor cannot make it loop, or with the first error.
pub(crate) fn every_item<'a, T, F, P>(read_page: F) -> impl Stream<Item = Result<T>> + Send + 'a
where
    T: Send + 'a,
    F: FnMut(Option<String>) -> P + Send + 'a,
    P: Future<Output = Result<Page<T>>> + Send + 'a,
{
    let pages = PagesState { read_page, cursor: None, done: false, buffered: VecDeque::new() };
    futures_util::stream::unfold(pages, |mut pages| async move {
        loop {
            if let Some(item) = pages.buffered.pop_front() {
                return Some((Ok(item), pages));
            }
            if pages.done {
                return None;
            }
            let read_with = pages.cursor.take();
            match (pages.read_page)(read_with.clone()).await {
                Ok(page) => {
                    pages.buffered.extend(page.items);
                    pages.done = page.next_cursor.is_none() || page.next_cursor == read_with;
                    pages.cursor = page.next_cursor;
                }
                Err(error) => {
                    pages.done = true;
                    return Some((Err(error), pages));
                }
            }
        }
    })
}

/// Reads a listing's stream to its end, stopping at its first error.
pub(crate) async fn read_listing<T>(stream: impl Stream<Item = Result<T>>) -> Result<Vec<T>> {
    use futures_util::StreamExt as _;
    let mut stream = std::pin::pin!(stream);
    let mut items = Vec::new();
    while let Some(item) = stream.next().await {
        items.push(item?);
    }
    Ok(items)
}
