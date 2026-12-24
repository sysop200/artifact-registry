-- +goose Up
-- Составные B-tree индексы для keyset-пагинации поиска (P1-5).
-- Исключают полный проход и сортировку (Seq Scan + Sort) при росте таблиц search_index и assets.
CREATE INDEX IF NOT EXISTS idx_search_keyset_modified
    ON search_index (last_modified DESC, name ASC, component_id ASC);

CREATE INDEX IF NOT EXISTS idx_assets_keyset_updated
    ON assets (updated_at DESC, path ASC, id ASC);

-- +goose Down
DROP INDEX IF EXISTS idx_assets_keyset_updated;
DROP INDEX IF EXISTS idx_search_keyset_modified;
