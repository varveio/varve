/**
 * The two shapes of a handle, here alone. SLUG_SHAPE is the pattern of the `Slug` schema and its
 * 222-character limit (api/v1/openapi.yaml); TYPED_ID_SHAPE is the shape of an ID, which no slug
 * may have (`extid.HasTypedShape` in internal/extid): a type code, an underscore and 20 base32hex
 * characters, of either case.
 */
export const SLUG_SHAPE = /^[a-z0-9](?:[a-z0-9._-]{0,220}[a-z0-9])?$/;
const TYPED_ID_SHAPE = /^[a-z][a-z0-9_]*_[0-9a-v]{20}$/i;

/** isTypedID says that text has an ID's shape. */
export const isTypedID = (text: string) => TYPED_ID_SHAPE.test(text);

/** isSlug says that text can be a slug: it has the form of one and is not an ID. */
export const isSlug = (text: string) => SLUG_SHAPE.test(text) && !isTypedID(text);
