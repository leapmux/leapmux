<template>
  <form class="settings">
    <label>Email <input v-model="email"></label>
    <button type="submit">
      Save settings
    </button>
    <Host>
      <Writer />
    </Host>
  </form>
</template>
