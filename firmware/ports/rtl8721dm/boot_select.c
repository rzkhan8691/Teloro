/*
 * Ameba-D bootloader image selection. BRING-UP ITEM.
 *
 * The Ameba-D bootloader chooses between the KM4 OTA1 and OTA2 images by
 * their header validity/version. Selecting an image therefore means marking
 * the wanted image valid and the other one invalid, using the OTA helper of
 * the SDK release in use (component/common/application/ota or the
 * sys_api OTA functions). That call is wired here during hardware bring-up
 * and verified with the power-loss OTA test on the bench.
 *
 * Until then both functions fail safe: selection reports an error, so the
 * firmware never switches to an image it could not mark, and OtaUpdater
 * returns OtaError::Activate.
 */
int teloro_bootloader_current(void) {
    /* BRING-UP: return the index of the running image (0 = OTA1, 1 = OTA2). */
    return 0;
}

int teloro_bootloader_select(int slot) {
    (void)slot;
    /* BRING-UP: mark `slot` as the image to boot next. */
    return -1;
}
