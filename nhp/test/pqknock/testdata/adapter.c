#include <ex.h>

_Static_assert(PUBLICKEY_BYTES == 144 && SECRETKEY_BYTES == 71 && SHARED_BYTES == 32,
               "expected MIKE conservative p566_77");

MIKE_API int lab_generate(uint8_t *pub, uint8_t *priv) {
    return mike_keypair(pub, priv);
}

MIKE_API int lab_exchange(uint8_t *out, const uint8_t *pub, const uint8_t *priv) {
    return mike_exchange(out, pub, priv);
}
